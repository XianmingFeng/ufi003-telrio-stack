package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

//go:embed static/*
var files embed.FS

type M = map[string]any

const (
	cfg              = "/etc/ufi-web/"
	legacyPBKDF2Iter = 600000
	pbkdf2Iterations = 65536
	sessionTTL       = 30 * 24 * time.Hour
)

var bridgeSocket = "/run/ufi-bridge/hub.sock"

var units = []string{"telrio-hub", "telrio-node", "tailscaled", "ufi-bridge", "ufi-led", "ufi-bark", "ufi-web"}
var restartable = []string{"telrio-hub", "telrio-node", "tailscaled", "ufi-bridge", "ufi-led", "ufi-bark"}
var bad = errors.New("参数无效")

func check(v bool, msg string) error {
	if !v {
		return errors.New(msg)
	}
	return nil
}
func run(d int, cmd string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(d)*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd, args...)
	c.Env = []string{"LC_ALL=C", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "NO_COLOR=1"}
	b, err := c.Output()
	return strings.TrimSpace(string(b)), err
}
func read(path string) string { b, _ := os.ReadFile(path); return strings.TrimSpace(string(b)) }
func num(x string) int64      { n, _ := strconv.ParseInt(x, 10, 64); return n }
func random(n int) string     { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func pairs(path, sep string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(read(path), "\n") {
		if k, v, ok := strings.Cut(l, sep); ok {
			m[k] = strings.TrimSpace(v)
		}
	}
	return m
}
func disk(path string) M {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return nil
	}
	return M{"total": s.Blocks * uint64(s.Bsize), "used": (s.Blocks - s.Bfree) * uint64(s.Bsize), "avail": s.Bavail * uint64(s.Bsize)}
}
func addr(name string) string {
	f, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	aa, _ := f.Addrs()
	for _, a := range aa {
		if ip, _, _ := net.ParseCIDR(a.String()); ip.To4() != nil {
			return ip.String()
		}
	}
	return ""
}
func ticks() (int64, int64) {
	row := strings.Fields(strings.SplitN(read("/proc/stat"), "\n", 2)[0])
	if len(row) < 9 {
		return 0, 0
	}
	var total int64
	for _, x := range row[1:9] {
		total += num(x)
	}
	return total, total - num(row[4]) - num(row[5])
}
func traffic() (int64, int64) {
	base := "/sys/class/net/wlan0/statistics/"
	return num(read(base + "rx_bytes")), num(read(base + "tx_bytes"))
}

type Sample struct {
	CPU    float64
	Mem    int64
	Temp   float64
	Rx, Tx int64
}

var mu sync.Mutex
var samples []Sample
var memory, temperature M

func monitor() {
	last, busy := ticks()
	r, t := traffic()
	stamp := time.Now()
	for {
		if len(samples) == 0 {
			time.Sleep(500 * time.Millisecond)
		} else {
			time.Sleep(3 * time.Second)
		}
		total, b := ticks()
		rx, tx := traffic()
		now := time.Now()
		elapsed := now.Sub(stamp).Seconds()
		stamp = now
		pct := float64(max(0, b-busy)) * 100 / float64(max(1, total-last))
		last, busy = total, b
		info := pairs("/proc/meminfo", ":")
		kb := func(k string) int64 { v, _, _ := strings.Cut(info[k], " "); return num(v) }
		ram := kb("MemTotal")
		av := kb("MemAvailable")
		mem := M{"total": ram, "avail": av, "swap": kb("SwapTotal") - kb("SwapFree"), "swapTotal": kb("SwapTotal")}
		var cpu, modem int64
		for i := 0; i < 5; i++ {
			base := "/sys/class/thermal/thermal_zone" + strconv.Itoa(i) + "/"
			n := num(read(base + "temp"))
			kind := read(base + "type")
			if strings.HasPrefix(kind, "cpu") {
				cpu = max(cpu, n)
			}
			if strings.HasPrefix(kind, "modem") {
				modem = n
			}
		}
		temp := M{"cpu": float64(cpu) / 1000, "modem": float64(modem) / 1000}
		s := Sample{float64(int(pct*10+.5)) / 10, ram - av, float64(cpu) / 1000, int64(float64(max(0, rx-r)) / elapsed), int64(float64(max(0, tx-t)) / elapsed)}
		r, t = rx, tx
		mu.Lock()
		memory = mem
		temperature = temp
		if len(samples) >= 60 {
			samples = samples[1:]
		}
		samples = append(samples, s)
		mu.Unlock()
	}
}
func live() M {
	var data M
	if json.Unmarshal([]byte(read("/run/ufi-led/live.json")), &data) != nil {
		return M{"online": false}
	}
	if data["flight"] == true {
		if pref := readCellPref(); pref != "" {
			data["mode"] = pref
		}
	}
	return data
}

type Cache struct {
	mu      sync.Mutex
	valid   time.Time
	val     M
	loaded  bool
	loading bool
	gen     uint64
}

// get returns the last value immediately. Expired entries trigger one
// background reload and are reported as not fresh until it finishes.
func (c *Cache) get(s int, load func() M) (M, bool) {
	c.mu.Lock()
	now := time.Now()
	if now.After(c.valid) && !c.loading {
		c.loading = true
		c.gen++
		g := c.gen
		ttl := time.Duration(s) * time.Second
		go func() {
			v := load()
			c.mu.Lock()
			if c.gen == g {
				c.val = v
				c.loaded = true
				c.valid = time.Now().Add(ttl)
			}
			c.loading = false
			c.mu.Unlock()
		}()
	}
	v := c.val
	fresh := c.loaded && !now.After(c.valid)
	c.mu.Unlock()
	return v, fresh
}
func (c *Cache) clear() {
	c.mu.Lock()
	c.valid = time.Time{}
	c.gen++
	c.mu.Unlock()
}

var system, radio, wifi Cache

func version(name string) string {
	s, _ := run(3, "/usr/local/bin/"+name, "--version")
	return strings.TrimPrefix(s, name+" ")
}

var hubVersion, nodeVersion, tsVersion, osVersion, kernel string

func versionInit() {
	hubVersion = version("telrio-hub")
	nodeVersion = version("telrio-node")
	st, _ := run(4, "/usr/bin/tailscale", "version")
	tsVersion = strings.Split(st, "\n")[0]
	kernel = read("/proc/sys/kernel/osrelease")
	osVersion = read("/etc/debian_version")
}
func tailnet() M {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/run/tailscale/tailscaled.sock")
	}}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://local-tailscaled.sock/localapi/v0/status?peers=false", nil)
	res, e := tr.RoundTrip(req)
	if e != nil {
		return M{"state": "Unavailable"}
	}
	defer res.Body.Close()
	var d struct {
		BackendState string
		Self         *struct {
			Online   bool
			DNSName  string
			HostName string
		}
		MagicDNSSuffix string
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 256*1024)).Decode(&d) != nil {
		return M{"state": "Unavailable"}
	}
	out := M{"state": d.BackendState, "online": false}
	if d.Self != nil {
		out["online"] = d.Self.Online && d.BackendState == "Running"
		out["dns"] = strings.TrimSuffix(d.Self.DNSName, ".")
		out["name"] = d.Self.HostName
	}
	out["net"] = d.MagicDNSSuffix
	return out
}

type barkConfig struct {
	Server        string   `json:"server"`
	DeviceKey     string   `json:"device_key"`
	DeviceKeys    []string `json:"device_keys"`
	Group         string   `json:"group"`
	Sound         string   `json:"sound"`
	Level         string   `json:"level"`
	Title         string   `json:"title"`
	IncludeSender bool     `json:"include_sender"`
	IncludeLine   bool     `json:"include_line"`
	SMSFile       string   `json:"sms_file"`
	StateFile     string   `json:"state_file"`
	BridgeSocket  string   `json:"bridge_socket"`
	DeviceID      string   `json:"device_id"`
	PollMS        int      `json:"poll_ms"`
	TimeoutSec    int      `json:"timeout_sec"`
	RetryMaxSec   int      `json:"retry_max_sec"`
	MaxPending    int      `json:"max_pending"`
	MaxSeen       int      `json:"max_seen"`
}

type barkState struct {
	Pending []json.RawMessage `json:"pending"`
}

func barkStatus(configPath, statePath string) M {
	out := M{"configured": false, "keys": 0, "pending": 0, "server": "https://api.day.app", "group": "短信"}
	var cfg barkConfig
	if raw := read(configPath); raw != "" && json.Unmarshal([]byte(raw), &cfg) == nil {
		keys := 0
		for _, key := range cfg.DeviceKeys {
			if strings.TrimSpace(key) != "" {
				keys++
			}
		}
		if keys == 0 && strings.TrimSpace(cfg.DeviceKey) != "" {
			keys = 1
		}
		out["configured"] = keys > 0
		out["keys"] = keys
		if server := strings.TrimSpace(cfg.Server); server != "" {
			out["server"] = server
		}
		if group := strings.TrimSpace(cfg.Group); group != "" {
			out["group"] = group
		}
	}
	var st barkState
	if raw := read(statePath); raw != "" && json.Unmarshal([]byte(raw), &st) == nil {
		out["pending"] = len(st.Pending)
	}
	return out
}

func barkInfo() M {
	return barkStatus(barkConfigPath, barkStatePath)
}

func services() M {
	out := M{}
	args := []string{"show", "--no-pager", "-p", "Id,MainPID,ActiveState,UnitFileState,NRestarts,ActiveEnterTimestampMonotonic"}
	for _, u := range units {
		args = append(args, u+".service")
	}
	data, _ := run(6, "/usr/bin/systemctl", args...)
	for _, s := range strings.Split(data, "\n\n") {
		fields := map[string]string{}
		for _, line := range strings.Split(s, "\n") {
			k, v, _ := strings.Cut(line, "=")
			fields[k] = v
		}
		k := strings.TrimSuffix(fields["Id"], ".service")
		if k == "" {
			continue
		}
		pid := num(fields["MainPID"])
		var rss int64
		if pid > 0 {
			info := pairs("/proc/"+strconv.FormatInt(pid, 10)+"/status", ":")
			v, _, _ := strings.Cut(info["VmRSS"], " ")
			rss = num(v)
		}
		out[k] = M{"state": fields["ActiveState"], "pid": pid, "rss": rss, "enabled": fields["UnitFileState"], "restarts": num(fields["NRestarts"]), "since": num(fields["ActiveEnterTimestampMonotonic"]) / 1000000}
	}
	rules, _ := run(2, "/usr/sbin/nft", "list", "table", "inet", "ufi_guard")
	protected := strings.Contains(rules, "chain local_out") && strings.Contains(rules, "chain transit") && strings.Count(rules, "oifname \"wwan*\"") >= 2
	return M{"svc": out, "ts": tailnet(), "guard": protected, "bark": barkInfo()}
}
func state() M {
	sys, sysFresh := system.get(10, services)
	nw, wifiFresh := wifi.get(20, wireless)
	sim := live()
	var rf M
	rfFresh := true
	if sim["online"] == true && sim["calls"] != true {
		rf, rfFresh = radio.get(60, signalInfo)
	}
	w := addr("wlan0")
	t := addr("tailscale0")
	up, _, _ := strings.Cut(read("/proc/uptime"), ".")
	esim := esimView()
	mu.Lock()
	defer mu.Unlock()
	display := append([]Sample{}, samples...)
	return M{"device": "example-node", "guard": sys["guard"], "version": osVersion, "kernel": kernel, "hub": hubVersion, "node": nodeVersion, "tsVersion": tsVersion,
		"now": time.Now().Unix(), "up": num(up), "mem": memory, "temp": temperature, "graph": display,
		"root": disk("/"), "data": disk("/srv/node-data"), "wear": read("/sys/block/mmcblk0/device/life_time"), "eol": read("/sys/block/mmcblk0/device/pre_eol_info"),
		"wifi": nw, "ip": w, "tip": t, "usb": addr("usb0"), "ts": sys["ts"], "svc": sys["svc"], "bark": sys["bark"], "sim": sim, "rf": rf, "esim": esim,
		"led": pairs("/run/ufi-led/status", "="), "timeSync": exists("/run/systemd/timesync/synchronized"), "stale": !(sysFresh && wifiFresh && rfFresh)}
}
func exists(path string) bool { _, err := os.Stat(path); return err == nil }

var radioPattern = regexp.MustCompile(`(?m)\+(CSQ|COPS|CEREG|CFUN|CESQ):\s*([^\r\n]+)`)

func signalInfo() M {
	// Only the spare port. Never issue registration, format or configuration commands.
	p := "/dev/wwan0at1"
	links, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, f := range links {
		if to, _ := os.Readlink(f); to == p {
			return nil
		}
	}
	fd, e := syscall.Open(p, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil
	}
	defer syscall.Close(fd)
	m := M{}
	for _, q := range []string{"AT+CFUN?", "AT+CSQ", "AT+COPS?", "AT+CEREG?", "AT+CESQ"} {
		if _, e = syscall.Write(fd, []byte(q+"\r")); e != nil {
			break
		}
		var s string
		for i := 0; i < 18; i++ {
			time.Sleep(20 * time.Millisecond)
			buf := make([]byte, 512)
			n, _ := syscall.Read(fd, buf)
			if n > 0 {
				s += string(buf[:n])
				if strings.Contains(s, "OK") || strings.Contains(s, "ERROR") {
					break
				}
			}
		}
		for _, mm := range radioPattern.FindAllStringSubmatch(s, -1) {
			v := strings.Split(strings.TrimSpace(mm[2]), ",")
			switch mm[1] {
			case "CFUN":
				m["power"] = v[0]
				if v[0] != "1" {
					return m
				}
			case "CSQ":
				if x, e := strconv.Atoi(v[0]); e == nil && x >= 0 && x <= 31 {
					m["rssi"] = x*2 - 113
				}
			case "CESQ":
				if len(v) > 5 {
					if x, e := strconv.Atoi(v[5]); e == nil && x >= 1 && x <= 97 {
						m["rsrp"] = x - 141
					}
				}
			case "COPS":
				if len(v) >= 3 {
					m["carrier"] = strings.Trim(v[2], " \"")
				}
				if len(v) > 3 {
					m["rat"] = v[3]
				}
			case "CEREG":
				if len(v) > 1 {
					m["reg"] = v[1]
				}
			}
		}
	}
	return m
}
func nm(args ...string) (string, error) {
	return run(32, "/usr/bin/nmcli", append([]string{"-w", "25", "-t", "-c", "no"}, args...)...)
}
func splitnm(line string) []string {
	var b strings.Builder
	var out []string
	esc := false
	for _, r := range line {
		if esc {
			b.WriteRune(r)
			esc = false
		} else if r == '\\' {
			esc = true
		} else if r == ':' {
			out = append(out, b.String())
			b.Reset()
		} else {
			b.WriteRune(r)
		}
	}
	return append(out, b.String())
}

type Profile struct {
	Name, ID     string
	Auto, Active bool
	Priority     int64
}

func profiles() []Profile {
	d, _ := nm("-f", "NAME,UUID,TYPE,AUTOCONNECT,AUTOCONNECT-PRIORITY,DEVICE", "connection", "show")
	r := []Profile{}
	for _, l := range strings.Split(d, "\n") {
		v := splitnm(l)
		if len(v) == 6 && v[2] == "802-11-wireless" && !strings.HasPrefix(strings.ToLower(v[0]), "failsafe") {
			r = append(r, Profile{v[0], v[1], v[3] == "yes", v[5] == "wlan0", num(v[4])})
		}
	}
	return r
}
func scan(force bool) ([]M, error) {
	mode := "no"
	if force {
		mode = "yes"
	}
	d, err := nm("-f", "IN-USE,SSID,SIGNAL,FREQ,SECURITY", "device", "wifi", "list", "ifname", "wlan0", "--rescan", mode)
	nets := []M{}
	seen := map[string]bool{}
	for _, l := range strings.Split(d, "\n") {
		v := splitnm(l)
		if len(v) != 5 || v[1] == "" || seen[v[1]] {
			continue
		}
		seen[v[1]] = true
		nets = append(nets, M{"active": v[0] == "*", "name": v[1], "signal": num(v[2]), "freq": v[3], "security": v[4]})
	}
	return nets, err
}
func wireless() M {
	ns, _ := scan(false)
	m := M{}
	for _, n := range ns {
		if n["active"] == true {
			m = n
			break
		}
	}
	m["profiles"] = profiles()
	for _, l := range strings.Split(read("/proc/net/route"), "\n") {
		f := strings.Fields(l)
		if len(f) > 3 && f[0] == "wlan0" && f[1] == "00000000" {
			b, e := hex.DecodeString(f[2])
			if e == nil && len(b) == 4 {
				m["gateway"] = net.IPv4(b[3], b[2], b[1], b[0]).String()
			}
		}
	}
	return m
}

type Action struct {
	Op, Target, SSID, PSK, Confirm string
	Priority                       int
	Auto                           bool
}

func clean(s string, n int) bool {
	return len(s) > 0 && len(s) <= n && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\r\n\x00") && !strings.ContainsRune(s, 65533)
}
func profile(a Action) error {
	defer wifi.clear()
	if a.Priority < -999 || a.Priority > 999 {
		return bad
	}
	profilesList := profiles()
	for _, v := range profilesList {
		if a.Op == "add" && v.Name == a.SSID {
			return errors.New("该网络已保存")
		}
		if a.Target != v.ID {
			continue
		}
		switch a.Op {
		case "edit":
			if a.PSK != "" {
				if !clean(a.PSK, 63) || len(a.PSK) < 8 {
					return errors.New("密码须为 8 至 63 字节")
				}
				if err := changePassword(v.ID, a.PSK); err != nil {
					return err
				}
			}
			_, e := nm("connection", "modify", "uuid", v.ID, "connection.autoconnect-priority", strconv.Itoa(a.Priority), "connection.autoconnect", strconv.FormatBool(a.Auto))
			return check(e == nil, "配置保存失败")
		case "connect":
			_, e := nm("connection", "up", "uuid", v.ID, "ifname", "wlan0")
			if e != nil {
				for _, old := range profilesList {
					if old.Active && old.ID != v.ID {
						go func(id string) { nm("con", "up", "uuid", id, "ifname", "wlan0"); wifi.clear() }(old.ID)
					}
				}
			}
			return check(e == nil, "连接失败，请核对信号和密码")
		case "forget":
			if v.Active {
				return errors.New("请先切换到其他网络")
			}
			_, e := nm("connection", "delete", "uuid", v.ID)
			return check(e == nil, "删除失败")
		}
	}
	if a.Op != "add" {
		return errors.New("网络已变化，请刷新")
	}
	if !clean(a.SSID, 32) || strings.ContainsAny(a.SSID, "\\;") || strings.HasPrefix(strings.ToLower(a.SSID), "failsafe") || !clean(a.PSK, 63) || len(a.PSK) < 8 {
		return errors.New("请核对网络名称和 WPA 密码")
	}
	id := read("/proc/sys/kernel/random/uuid")
	if len(id) != 36 {
		return bad
	}
	body := fmt.Sprintf("[connection]\nid=%s\nuuid=%s\ntype=wifi\ninterface-name=wlan0\nautoconnect=%t\nautoconnect-priority=%d\n\n[wifi]\nmode=infrastructure\nssid=%s\n\n[wifi-security]\nkey-mgmt=wpa-psk\npsk=%s\n\n[ipv4]\nmethod=auto\n\n[ipv6]\nmethod=auto\n", a.SSID, id, a.Auto, a.Priority, a.SSID, strings.ReplaceAll(a.PSK, `\`, `\\`))
	path := "/etc/NetworkManager/system-connections/" + id + ".nmconnection"
	if e := saveKeyfile(path, body); e != nil {
		return e
	}
	return nil
}
func saveKeyfile(path, body string) error {
	tmp, e := os.CreateTemp(filepath.Dir(path), ".ufi-*")
	if e != nil {
		return errors.New("无法创建网络配置")
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.WriteString(body)
	err := tmp.Close()
	if e != nil || err != nil || os.Rename(tmp.Name(), path) != nil {
		return errors.New("无法保存网络配置")
	}
	_, e = nm("connection", "load", path)
	return check(e == nil, "NetworkManager 无法加载配置")
}
func changePassword(id, s string) error {
	path := "/etc/NetworkManager/system-connections/" + id + ".nmconnection"
	if !regexp.MustCompile("^[a-f0-9-]{36}$").MatchString(id) {
		return bad
	}
	b := read(path)
	p := regexp.MustCompile("(?m)^psk=.*$")
	if !p.MatchString(b) || !strings.Contains(b, "uuid="+id) {
		return errors.New("非本机创建的配置，请使用 USB 管理")
	}
	b = p.ReplaceAllStringFunc(b, func(_ string) string { return "psk=" + strings.ReplaceAll(s, `\`, `\\`) })
	return saveKeyfile(path, b+"\n")
}
func bridgeCell(cmd string) error {
	conn, e := net.DialTimeout("unix", bridgeSocket, 3*time.Second)
	if e != nil {
		return errors.New("Telrio 控制会话未连接")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(22 * time.Second))
	body, _ := json.Marshal(M{"v": 1, "op": "command", "id": 1, "name": "cell", "action": cmd})
	if _, e = conn.Write(append(body, '\n')); e != nil {
		return errors.New("未能发送操作")
	}
	var res struct {
		Ok    bool   `json:"ok"`
		Error string `json:"error"`
	}
	e = json.NewDecoder(conn).Decode(&res)
	radio.clear()
	if e != nil {
		return errors.New("等待线路超时，请核对状态")
	}
	if res.Ok {
		return nil
	}
	if res.Error == "no_hub_session" || res.Error == "hub_disconnected" {
		return errors.New("Telrio 控制会话未连接")
	}
	return check(false, "Telrio 暂不能执行该操作")
}

func cell(cmd string) error {
	if cmd != "on" && cmd != "off" && cmd != "volte" && cmd != "vowifi" {
		return bad
	}
	if cmd == "volte" || cmd == "vowifi" {
		if live()["flight"] == true {
			if saveCellPref(cmd) != nil {
				return errors.New("保存接入偏好失败")
			}
			radio.clear()
			return nil
		}
		if err := bridgeCell(cmd); err != nil {
			return err
		}
		_ = saveCellPref(cmd)
		return nil
	}
	if cmd == "off" {
		pref := ""
		if mode, ok := live()["mode"].(string); ok && (mode == "volte" || mode == "vowifi") {
			pref = mode
		}
		if err := bridgeCell("off"); err != nil {
			return err
		}
		if pref != "" {
			_ = saveCellPref(pref)
		}
		return nil
	}
	if err := bridgeCell("on"); err != nil {
		return err
	}
	if readCellPref() == "volte" {
		if err := bridgeCell("volte"); err != nil {
			return errors.New("蜂窝已开启，但恢复 VoLTE 偏好失败")
		}
	}
	return nil
}

var actMu sync.Mutex
var recent []M
var eventMu sync.Mutex

func note(op string, ok bool) {
	eventMu.Lock()
	defer eventMu.Unlock()
	recent = append([]M{{"time": time.Now().Unix(), "op": op, "ok": ok}}, recent...)
	if len(recent) > 20 {
		recent = recent[:20]
	}
}
func apply(a Action) (M, error) {
	if !actMu.TryLock() {
		return nil, errors.New("另一操作正在执行")
	}
	defer actMu.Unlock()
	if a.Op == "scan" {
		d, e := scan(true)
		wifi.clear()
		return M{"nets": d}, check(e == nil, "扫描失败")
	}
	if a.Op == "events" {
		eventMu.Lock()
		defer eventMu.Unlock()
		return M{"items": recent}, nil
	}
	if a.Op != "led" && a.Op != "edit" && a.Op != "add" && a.Confirm != "yes" {
		return nil, bad
	}
	if a.Op != "led" && a.Op != "edit" && live()["calls"] == true {
		return nil, errors.New("通话进行中，停止操作")
	}
	var err error
	tag := a.Op
	switch a.Op {
	case "add", "edit", "forget", "connect":
		err = profile(a)
	case "tail":
		switch tailnet()["state"] {
		case "NeedsLogin", "Stopped":
			ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
			defer cancel()
			args := []string{"up", "--timeout=10s", "--accept-dns=false", "--accept-routes=false"}
			if host := read(cfg + "tailnet-hostname"); host != "" {
				args = append(args, "--hostname="+host)
			}
			resp, e := exec.CommandContext(ctx, "/usr/bin/tailscale", args...).CombinedOutput()
			system.clear()
			match := regexp.MustCompile(`https://login[.]tailscale[.]com/a/[a-zA-Z0-9_-]+`).Find(resp)
			if len(match) > 0 {
				note("tail", true)
				return M{"url": string(match)}, nil
			}
			err = check(e == nil, "未取得授权地址，请检查网络和系统时间")
		default:
			return nil, errors.New("当前状态无需登录，请刷新")
		}
	case "cell":
		err = cell(a.Target)
		if err != bad {
			tag += "." + a.Target
		}
	case "led":
		if a.Target != "on" && a.Target != "off" {
			return nil, bad
		}
		_, e := run(6, "/usr/local/sbin/ufi-ledctl", a.Target)
		err = check(e == nil, "灯控不可用，请确认已开启且未在通话")
		tag += "." + a.Target
	case "restart":
		if !allowed(a.Target, restartable) {
			return nil, bad
		}
		_, e := run(12, "/usr/bin/systemctl", "--no-block", "restart", a.Target+".service")
		err = check(e == nil, "重启未提交")
		tag += "." + a.Target
		system.clear()
	case "reboot", "poweroff":
		go func() { time.Sleep(time.Second); run(15, "/usr/bin/systemctl", "--no-block", a.Op) }()
	default:
		return nil, bad
	}
	note(tag, err == nil)
	return M{"ok": err == nil}, err
}
func allowed(s string, xs []string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

var authMu sync.Mutex
var sessions = map[string]time.Time{}

type attempt struct {
	start time.Time
	n     int
}

var attempts = map[string]attempt{}
var credentialPath = "/var/lib/ufi-web/admin.hash"
var passDigest []byte
var passIterations = pbkdf2Iterations
var credGeneration uint64
var credMu sync.Mutex
var credWriteMu sync.Mutex
var deriveSem = make(chan struct{}, 1)

func derive(password string, salt []byte, iterations int) []byte {
	deriveSem <- struct{}{}
	defer func() { <-deriveSem }()
	h, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		panic("password derivation failed")
	}
	return h
}
func currentCred() ([]byte, int, uint64) {
	credMu.Lock()
	defer credMu.Unlock()
	return passDigest, passIterations, credGeneration
}
func checkDigest(password string, digest []byte, iterations int) bool {
	if len(digest) != 48 {
		return false
	}
	return subtle.ConstantTimeCompare(derive(password, digest[:16], iterations), digest[16:]) == 1
}
func storePassword(password string) error { return storePasswordIf(password, 0, false) }
func storePasswordIf(password string, expected uint64, conditional bool) error {
	credWriteMu.Lock()
	defer credWriteMu.Unlock()
	if conditional {
		if _, _, gen := currentCred(); gen != expected {
			return errors.New("凭据已变化")
		}
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	next := make([]byte, 4+16+32)
	binary.BigEndian.PutUint32(next[:4], uint32(pbkdf2Iterations))
	copy(next[4:20], salt)
	copy(next[20:], derive(password, salt, pbkdf2Iterations))
	dir := filepath.Dir(credentialPath)
	f, e := os.CreateTemp(dir, ".admin-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(next); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), credentialPath); e != nil {
		return e
	}
	credMu.Lock()
	passDigest = next[4:]
	passIterations = pbkdf2Iterations
	credGeneration++
	credMu.Unlock()
	if d, e := os.Open(dir); e == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
func loadPassword() error {
	b, e := os.ReadFile(credentialPath)
	if os.IsNotExist(e) {
		pw := read(cfg + "admin")
		if len(pw) < 20 {
			return errors.New("missing initial credential")
		}
		return storePassword(pw)
	}
	if e != nil {
		return errors.New("invalid password store")
	}
	var digest []byte
	iterations := pbkdf2Iterations
	switch len(b) {
	case 48:
		digest = b
		iterations = legacyPBKDF2Iter
	case 52:
		iterations = int(binary.BigEndian.Uint32(b[:4]))
		if iterations < 1000 || iterations > 10000000 {
			return errors.New("invalid password store")
		}
		digest = b[4:]
	default:
		return errors.New("invalid password store")
	}
	credMu.Lock()
	passDigest = digest
	passIterations = iterations
	credGeneration++
	credMu.Unlock()
	return nil
}
func matches(password string) bool {
	digest, iterations, _ := currentCred()
	return checkDigest(password, digest, iterations)
}
func matchesCred(password string) (bool, uint64) {
	digest, iterations, gen := currentCred()
	return checkDigest(password, digest, iterations), gen
}
func sessionPath() string { return filepath.Join(filepath.Dir(credentialPath), "sessions.json") }
func saveSessionsLocked() {
	m := map[string]int64{}
	now := time.Now()
	for k, v := range sessions {
		if len(k) == 64 && v.After(now) {
			m[k] = v.Unix()
		}
	}
	b, e := json.Marshal(m)
	if e != nil {
		return
	}
	path := sessionPath()
	f, e := os.CreateTemp(filepath.Dir(path), ".sessions-")
	if e != nil {
		return
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return
	}
	if f.Close() != nil {
		return
	}
	os.Rename(f.Name(), path)
}
func loadSessions() {
	b, e := os.ReadFile(sessionPath())
	if e != nil {
		return
	}
	var saved map[string]int64
	if json.Unmarshal(b, &saved) != nil {
		return
	}
	now := time.Now()
	for k, v := range saved {
		if len(k) == 64 && time.Unix(v, 0).After(now) {
			sessions[k] = time.Unix(v, 0)
		}
	}
}
func purgeLocked(now time.Time) {
	removed := false
	for k, v := range sessions {
		if v.Before(now) {
			delete(sessions, k)
			removed = true
		}
	}
	if removed {
		saveSessionsLocked()
	}
	for k, v := range attempts {
		if now.Sub(v.start) > time.Minute {
			delete(attempts, k)
		}
	}
}
func cookieName(r *http.Request) string {
	if secureReq(r) {
		return "__Host-ufi"
	}
	return "ufi_usb"
}
func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName(r), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: secureReq(r), SameSite: http.SameSiteStrictMode})
}

type PasswordChange struct{ Current, Next, Repeat string }

func changePasswordUI(w http.ResponseWriter, r *http.Request, in PasswordChange) {
	key := cookieName(r)
	authMu.Lock()
	c, e := r.Cookie(key)
	if e != nil || !sessions[c.Value].After(time.Now()) {
		authMu.Unlock()
		result(w, 401, M{"error": "请重新登录"})
		return
	}
	authMu.Unlock()
	fail := func(msg string) { result(w, 400, M{"error": msg}) }
	if in.Next != in.Repeat {
		fail("两次输入的新密码不一致")
		return
	}
	if n := utf8.RuneCountInString(in.Next); n < 12 || n > 128 || strings.TrimSpace(in.Next) == "" {
		fail("新密码须为 12–128 个字符")
		return
	}
	authMu.Lock()
	if attempts["change"].n >= 6 {
		authMu.Unlock()
		result(w, 429, M{"error": "请稍后再试"})
		return
	}
	authMu.Unlock()
	ok, gen := matchesCred(in.Current)
	authMu.Lock()
	if c, e := r.Cookie(key); e != nil || !sessions[c.Value].After(time.Now()) {
		authMu.Unlock()
		result(w, 401, M{"error": "请重新登录"})
		return
	}
	a := attempts["change"]
	if a.n >= 6 {
		authMu.Unlock()
		result(w, 429, M{"error": "请稍后再试"})
		return
	}
	if !ok {
		if a.n == 0 {
			a.start = time.Now()
		}
		a.n++
		attempts["change"] = a
		authMu.Unlock()
		fail("当前密码错误")
		return
	}
	authMu.Unlock()
	if in.Current == in.Next {
		fail("新密码与当前密码相同")
		return
	}
	if storePasswordIf(in.Next, gen, true) != nil {
		result(w, 500, M{"error": "保存失败，原密码仍有效"})
		return
	}
	authMu.Lock()
	clear(sessions)
	clear(attempts)
	saveSessionsLocked()
	authMu.Unlock()
	setSessionCookie(w, r, "", -1)
	result(w, 200, M{"ok": true})
}

func sessionAuth(r *http.Request, w http.ResponseWriter) bool {
	authMu.Lock()
	defer authMu.Unlock()
	purgeLocked(time.Now())
	c, e := r.Cookie(cookieName(r))
	if e != nil {
		return false
	}
	_, ok := sessions[c.Value]
	if r.URL.Path == "/api/logout" {
		delete(sessions, c.Value)
		saveSessionsLocked()
		setSessionCookie(w, r, "", -1)
	}
	return ok
}

func auth(r *http.Request, w http.ResponseWriter, in *Login) bool {
	if in == nil {
		return sessionAuth(r, w)
	}
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	authMu.Lock()
	purgeLocked(time.Now())
	a := attempts[peer]
	blocked := a.n >= 6 || len(attempts) > 256
	authMu.Unlock()
	if blocked {
		return false
	}
	ok, gen := matchesCred(in.Password)
	if in.User != "admin" {
		ok = false
	}
	if ok {
		if _, iterations, _ := currentCred(); iterations != pbkdf2Iterations {
			if storePasswordIf(in.Password, gen, true) == nil {
				_, _, gen = currentCred()
			}
		}
	}
	authMu.Lock()
	defer authMu.Unlock()
	now := time.Now()
	purgeLocked(now)
	a = attempts[peer]
	if a.n >= 6 || len(attempts) > 256 {
		return false
	}
	if !ok {
		if a.n == 0 {
			a.start = now
		}
		a.n++
		attempts[peer] = a
		return false
	}
	if _, _, cur := currentCred(); cur != gen {
		return false
	}
	delete(attempts, peer)
	name := cookieName(r)
	if c, e := r.Cookie(name); e == nil {
		delete(sessions, c.Value)
	}
	if len(sessions) >= 32 {
		for k := range sessions {
			delete(sessions, k)
			break
		}
	}
	id := random(32)
	sessions[id] = now.Add(sessionTTL)
	saveSessionsLocked()
	setSessionCookie(w, r, id, int(sessionTTL.Seconds()))
	return true
}

type Login struct{ User, Password string }

func result(w http.ResponseWriter, code int, m M) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(m)
}

type asset struct {
	raw    []byte
	gz     []byte
	etag   string
	etagGz string
	ctype  string
}

func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	w, e := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if e != nil {
		return nil
	}
	if _, e = w.Write(b); e != nil {
		return nil
	}
	if w.Close() != nil {
		return nil
	}
	return buf.Bytes()
}
func makeAssetFrom(b []byte, ctype string, compress bool) asset {
	h := sha256.Sum256(b)
	a := asset{raw: b, etag: `"` + hex.EncodeToString(h[:8]) + `"`, ctype: ctype}
	if compress {
		a.gz = gzipBytes(b)
		if len(a.gz) > 0 && len(a.gz) < len(b) {
			a.etagGz = strings.TrimSuffix(a.etag, `"`) + `-gz"`
		} else {
			a.gz = nil
		}
	}
	return a
}
func makeAsset(name, ctype string, compress bool) asset {
	b, _ := files.ReadFile("static/" + name)
	return makeAssetFrom(b, ctype, compress)
}

var (
	indexAsset   asset
	assetVersion string
	staticAssets = map[string]asset{}
	iconAssets   = map[string]asset{}
)

func init() { initAssets() }

func initAssets() {
	js := makeAsset("ui.js", "text/javascript; charset=utf-8", true)
	css := makeAsset("ui.css", "text/css; charset=utf-8", true)
	staticAssets["/ui.js"] = js
	staticAssets["/ui.css"] = css
	assetVersion = js.etag[1:9] + css.etag[1:9]
	raw, _ := files.ReadFile("static/index.html")
	raw = bytes.ReplaceAll(raw, []byte(`"/ui.js"`), []byte(`"/ui.js?v=`+assetVersion+`"`))
	raw = bytes.ReplaceAll(raw, []byte(`"/ui.css"`), []byte(`"/ui.css?v=`+assetVersion+`"`))
	indexAsset = makeAssetFrom(raw, "text/html; charset=utf-8", true)
	icons := map[string][2]string{
		"/apple-touch-icon.png":             {"icon-180.png", "image/png"},
		"/apple-touch-icon-precomposed.png": {"icon-180.png", "image/png"},
		"/icon-180.png":                     {"icon-180.png", "image/png"},
		"/icon-192.png":                     {"icon-192.png", "image/png"},
		"/icon-512.png":                     {"icon-512.png", "image/png"},
		"/icon-32.png":                      {"icon-32.png", "image/png"},
		"/favicon.ico":                      {"icon-32.png", "image/png"},
		"/manifest.webmanifest":             {"manifest.webmanifest", "application/manifest+json"},
	}
	for path, v := range icons {
		iconAssets[path] = makeAsset(v[0], v[1], false)
	}
}
func etagMatch(header, tag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == tag || part == "*" {
			return true
		}
	}
	return false
}
func serveAsset(w http.ResponseWriter, r *http.Request, a asset, cache string, compressible bool) {
	w.Header().Set("Content-Type", a.ctype)
	w.Header().Set("Cache-Control", cache)
	tag := a.etag
	body := a.raw
	if compressible {
		w.Header().Set("Vary", "Accept-Encoding")
		if a.etagGz != "" && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			tag = a.etagGz
			body = a.gz
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	w.Header().Set("ETag", tag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

var serveName atomic.Value

func currentServeName() string {
	name, _ := serveName.Load().(string)
	return name
}

func trustedServe(r *http.Request) bool {
	name := currentServeName()
	if name == "" || r.TLS != nil {
		return false
	}
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	return peer == "127.0.0.1" && (r.Host == name || r.Host == name+":443")
}
func secureReq(r *http.Request) bool { return r.TLS != nil || trustedServe(r) }
func serve(w http.ResponseWriter, r *http.Request) {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(remote)
	if !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&192 == 64) {
		w.WriteHeader(403)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'; style-src 'self' 'unsafe-inline'")
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	if !secureReq(r) && host != "127.0.0.1" && host != "localhost" {
		w.WriteHeader(403)
		return
	}
	if r.TLS != nil && net.ParseIP(host) == nil {
		local, _ := os.Hostname()
		if host != local && host != local+".local" {
			w.WriteHeader(403)
			return
		}
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, e := url.Parse(origin)
		if e != nil || u.Host != r.Host || (secureReq(r) != (u.Scheme == "https")) {
			w.WriteHeader(403)
			return
		}
	}
	if r.Method == "GET" {
		if a, ok := iconAssets[r.URL.Path]; ok {
			serveAsset(w, r, a, "public, max-age=3600", false)
			return
		}
		if r.URL.Path == "/" {
			serveAsset(w, r, indexAsset, "no-cache", true)
			return
		}
		if a, ok := staticAssets[r.URL.Path]; ok {
			cache := "no-cache"
			if r.URL.Query().Get("v") == assetVersion {
				cache = "public, max-age=31536000, immutable"
			}
			serveAsset(w, r, a, cache, true)
			return
		}
	}
	if r.Header.Get("X-UFI") != "1" {
		w.WriteHeader(403)
		return
	}
	parse := func(v any) bool { return json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(v) == nil }
	if r.Method == "POST" && r.URL.Path == "/api/login" {
		var in Login
		if parse(&in) && auth(r, w, &in) {
			result(w, 200, M{"ok": true})
		} else {
			result(w, 401, M{"error": "账号或密码错误，连续失败请稍后再试"})
		}
		return
	}
	if r.URL.Path == "/api/logout" && r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/session" {
		result(w, 200, M{"ok": auth(r, w, nil)})
		return
	}
	if !auth(r, w, nil) {
		result(w, 401, M{"error": "请登录"})
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/status":
		result(w, 200, state())
	case r.Method == "GET" && r.URL.Path == "/api/settings":
		result(w, 200, settingsView())
	case r.Method == "POST" && r.URL.Path == "/api/settings":
		var in settingsInput
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in) != nil {
			result(w, 400, M{"error": "请检查输入"})
			return
		}
		if e := saveSettings(in); e != nil {
			result(w, 400, M{"error": e.Error()})
			return
		}
		result(w, 200, M{"ok": true})
	case r.Method == "POST" && r.URL.Path == "/api/logout":
		result(w, 200, M{"ok": true})
	case r.Method == "POST" && r.URL.Path == "/api/password":
		var in PasswordChange
		if !parse(&in) {
			result(w, 400, M{"error": "请检查输入"})
			return
		}
		changePasswordUI(w, r, in)
	case r.Method == "GET" && r.URL.Path == "/api/esim":
		result(w, 200, esimView())
	case r.Method == "POST" && r.URL.Path == "/api/esim":
		var in esimRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, esimMaxBody)).Decode(&in) != nil {
			result(w, 400, M{"error": "请检查输入"})
			return
		}
		m, e := esimAction(in)
		if e != nil {
			result(w, 400, M{"error": e.Error()})
		} else {
			result(w, 200, m)
		}
	case r.Method == "POST" && r.URL.Path == "/api/action":
		var a Action
		if !parse(&a) {
			w.WriteHeader(400)
			return
		}
		m, e := apply(a)
		if e != nil {
			result(w, 400, M{"error": e.Error()})
		} else {
			result(w, 200, m)
		}
	default:
		w.WriteHeader(404)
	}
}
func server(addr string) *http.Server {
	return &http.Server{Addr: addr, Handler: http.HandlerFunc(serve), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 340 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ErrorLog: log.New(io.Discard, "", 0)}
}
func main() {
	serveName.Store(read(serveNamePath))
	if err := loadPassword(); err != nil {
		log.Fatal(err)
	}
	loadSessions()
	versionInit()
	go monitor()
	go state()
	go func() { log.Fatal(server("127.0.0.1:8180").ListenAndServe()) }()
	l, err := net.Listen("tcp4", "0.0.0.0:8443")
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(server("0.0.0.0:8443").ServeTLS(l, cfg+"panel.crt", cfg+"panel.key"))
}
