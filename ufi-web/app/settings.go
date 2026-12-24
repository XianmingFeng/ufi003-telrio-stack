package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	barkConfigPath      = "/etc/ufi-bark/config.json"
	barkStatePath       = "/var/lib/ufi-bark/state.json"
	bridgeConfigPath    = "/etc/ufi-bridge/config.json"
	serveNamePath       = cfg + "serve-name"
	tailnetHostnamePath = cfg + "tailnet-hostname"
	cellPrefPath        = cfg + "cell-pref"
)

const (
	bridgeDefaultHubAddr    = "127.0.0.1:9472"
	bridgeDefaultHubEnv     = "/etc/telrio/hub.env"
	bridgeDefaultSocket     = "/run/ufi-bridge/hub.sock"
	bridgeDefaultClientName = "UFI003 Bridge"
	bridgeDefaultReconnect  = 3
)

var (
	hostLabelPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	timezonePattern  = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,64}$`)
)

type settingsInput struct {
	Section string `json:"section"`

	Server        string   `json:"server"`
	AddKeys       []string `json:"add_keys"`
	RemoveKeys    []string `json:"remove_keys"`
	ClearKeys     bool     `json:"clear_keys"`
	Group         string   `json:"group"`
	Sound         string   `json:"sound"`
	Level         string   `json:"level"`
	Title         string   `json:"title"`
	IncludeSender *bool    `json:"include_sender"`
	IncludeLine   *bool    `json:"include_line"`
	SMSFile       string   `json:"sms_file"`
	StateFile     string   `json:"state_file"`
	BridgeSocket  string   `json:"bridge_socket"`
	PollMS        int      `json:"poll_ms"`
	TimeoutSec    int      `json:"timeout_sec"`
	RetryMaxSec   int      `json:"retry_max_sec"`
	MaxPending    int      `json:"max_pending"`
	MaxSeen       int      `json:"max_seen"`

	ClientName    string `json:"client_name"`
	ReconnectSecs int    `json:"reconnect_secs"`

	ServeName       string `json:"serve_name"`
	TailnetHostname string `json:"tailnet_hostname"`

	Timezone string `json:"timezone"`
	NTP      *bool  `json:"ntp"`
}

func settingsView() M {
	return M{
		"bark":   barkSettingsView(),
		"bridge": bridgeSettingsView(),
		"web":    webSettingsView(),
		"system": systemSettingsView(),
		"led":    M{"dark": exists("/etc/ufi-led/dark")},
	}
}

func saveSettings(in settingsInput) error {
	switch in.Section {
	case "bark":
		return saveBark(in)
	case "bridge":
		return saveBridge(in)
	case "web":
		return saveWeb(in)
	case "system":
		return saveSystem(in)
	default:
		return errors.New("未知设置分类")
	}
}

func barkDefaults() barkConfig {
	return barkConfig{
		Server:        "https://api.day.app",
		Group:         "短信",
		Level:         "timeSensitive",
		Title:         "新短信",
		IncludeSender: true,
		SMSFile:       "/srv/node-data/telrio/node/sms.jsonl",
		StateFile:     "/var/lib/ufi-bark/state.json",
		BridgeSocket:  bridgeDefaultSocket,
		PollMS:        1000,
		TimeoutSec:    10,
		RetryMaxSec:   60,
		MaxPending:    100,
		MaxSeen:       2000,
	}
}

func loadBarkConfig() (barkConfig, error) {
	out := barkDefaults()
	raw := read(barkConfigPath)
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, err
	}
	return out, nil
}

func effectiveBarkKeys(c barkConfig) []string {
	var keys []string
	for _, key := range c.DeviceKeys {
		if key = strings.TrimSpace(key); key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		if key := strings.TrimSpace(c.DeviceKey); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

func barkKeyCount(c barkConfig) int { return len(effectiveBarkKeys(c)) }

func keyID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:4])
}

func maskKey(key string) string {
	runes := []rune(key)
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= 4 {
		return strings.Repeat("•", len(runes))
	}
	keep := 4
	if len(runes) < 10 {
		keep = 2
	}
	if len(runes) <= keep*2 {
		return string(runes[:keep]) + strings.Repeat("•", len(runes)-keep)
	}
	return string(runes[:keep]) + "••••••••" + string(runes[len(runes)-keep:])
}

func barkKeyItems(cfg barkConfig) []M {
	keys := effectiveBarkKeys(cfg)
	items := make([]M, 0, len(keys))
	for _, key := range keys {
		items = append(items, M{"id": keyID(key), "masked": maskKey(key)})
	}
	return items
}

func barkSettingsView() M {
	cfg, err := loadBarkConfig()
	keys := barkKeyCount(cfg)
	out := M{
		"server":         cfg.Server,
		"group":          cfg.Group,
		"sound":          cfg.Sound,
		"level":          cfg.Level,
		"title":          cfg.Title,
		"include_sender": cfg.IncludeSender,
		"include_line":   cfg.IncludeLine,
		"sms_file":       cfg.SMSFile,
		"state_file":     cfg.StateFile,
		"bridge_socket":  cfg.BridgeSocket,
		"poll_ms":        cfg.PollMS,
		"timeout_sec":    cfg.TimeoutSec,
		"retry_max_sec":  cfg.RetryMaxSec,
		"max_pending":    cfg.MaxPending,
		"max_seen":       cfg.MaxSeen,
		"keys":           keys,
		"configured":     keys > 0,
		"key_items":      barkKeyItems(cfg),
	}
	if err != nil {
		out["load_error"] = "现有配置文件解析失败，保存后将重写为当前表单内容"
	}
	return out
}

func cleanKeys(keys []string) []string {
	var out []string
	for _, key := range keys {
		if key = strings.TrimSpace(key); key != "" {
			out = append(out, key)
		}
	}
	return out
}

func updateBarkConfig(in settingsInput) error {
	cfg, err := loadBarkConfig()
	if err != nil {
		cfg = barkDefaults()
	}
	cfg.Server = strings.TrimSpace(in.Server)
	cfg.Group = strings.TrimSpace(in.Group)
	cfg.Sound = strings.TrimSpace(in.Sound)
	cfg.Level = strings.TrimSpace(in.Level)
	cfg.Title = strings.TrimSpace(in.Title)
	if in.IncludeSender != nil {
		cfg.IncludeSender = *in.IncludeSender
	}
	if in.IncludeLine != nil {
		cfg.IncludeLine = *in.IncludeLine
	}
	cfg.SMSFile = strings.TrimSpace(in.SMSFile)
	cfg.StateFile = strings.TrimSpace(in.StateFile)
	cfg.BridgeSocket = strings.TrimSpace(in.BridgeSocket)
	cfg.PollMS = in.PollMS
	cfg.TimeoutSec = in.TimeoutSec
	cfg.RetryMaxSec = in.RetryMaxSec
	cfg.MaxPending = in.MaxPending
	cfg.MaxSeen = in.MaxSeen

	var remain []string
	if !in.ClearKeys {
		remove := map[string]bool{}
		for _, id := range in.RemoveKeys {
			if id = strings.TrimSpace(id); id != "" {
				remove[id] = true
			}
		}
		for _, key := range effectiveBarkKeys(cfg) {
			if !remove[keyID(key)] {
				remain = append(remain, key)
			}
		}
	}
	for _, key := range cleanKeys(in.AddKeys) {
		duplicate := false
		for _, existing := range remain {
			if existing == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			remain = append(remain, key)
		}
	}
	if remain == nil {
		remain = []string{}
	}
	cfg.DeviceKeys = remain
	cfg.DeviceKey = ""
	if err := validateBarkConfig(cfg); err != nil {
		return err
	}
	if err := writeJSONFile(barkConfigPath, cfg, 0o600); err != nil {
		return fmt.Errorf("保存 Bark 配置失败: %w", err)
	}
	return nil
}

func validateBarkConfig(cfg barkConfig) error {
	u, err := url.Parse(cfg.Server)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("Bark 服务器须为带主机名的 http(s) 地址")
	}
	switch cfg.Level {
	case "", "active", "timeSensitive", "passive", "critical":
	default:
		return errors.New("Bark 通知级别无效")
	}
	if cfg.SMSFile == "" || cfg.StateFile == "" {
		return errors.New("短信文件与状态文件路径不能为空")
	}
	if cfg.BridgeSocket != "" && !strings.HasPrefix(cfg.BridgeSocket, "/") {
		return errors.New("桥接器套接字须为绝对路径或留空")
	}
	if cfg.PollMS < 100 || cfg.PollMS > 3600000 ||
		cfg.TimeoutSec < 1 || cfg.TimeoutSec > 300 ||
		cfg.RetryMaxSec < 1 || cfg.RetryMaxSec > 3600 ||
		cfg.MaxPending < 1 || cfg.MaxPending > 10000 ||
		cfg.MaxSeen < 1 || cfg.MaxSeen > 1000000 {
		return errors.New("轮询、超时、重试或队列上限超出允许范围")
	}
	return nil
}

func saveBark(in settingsInput) error {
	if err := updateBarkConfig(in); err != nil {
		return err
	}
	return restartUnit("ufi-bark")
}

func loadBridgeFile() map[string]any {
	out := map[string]any{}
	raw := read(bridgeConfigPath)
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func bridgeString(file map[string]any, key, fallback string) string {
	if value, ok := file[key].(string); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return fallback
}

func bridgeSettingsView() M {
	host, _ := os.Hostname()
	if host == "" {
		host = "example-node"
	}
	file := loadBridgeFile()
	target := bridgeString(file, "target", host)
	reconnect := bridgeDefaultReconnect
	if value, ok := file["reconnect_secs"].(float64); ok && value >= 1 && value == float64(int(value)) {
		reconnect = int(value)
	}
	return M{
		"hub_addr":       bridgeString(file, "hub_addr", bridgeDefaultHubAddr),
		"hub_env":        bridgeString(file, "hub_env", bridgeDefaultHubEnv),
		"socket":         bridgeString(file, "socket", bridgeDefaultSocket),
		"target":         target,
		"client_id":      bridgeString(file, "client_id", target+"-local-led-v1"),
		"client_name":    bridgeString(file, "client_name", bridgeDefaultClientName),
		"reconnect_secs": reconnect,
	}
}

func updateBridgeConfig(in settingsInput) error {
	name := strings.TrimSpace(in.ClientName)
	if name == "" || len([]rune(name)) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return errors.New("客户端名称须为 1–64 个字符且不含控制字符")
	}
	if in.ReconnectSecs < 1 || in.ReconnectSecs > 3600 {
		return errors.New("重连间隔须在 1–3600 秒之间")
	}
	file := loadBridgeFile()
	file["client_name"] = name
	file["reconnect_secs"] = in.ReconnectSecs
	if err := writeJSONFile(bridgeConfigPath, file, 0o600); err != nil {
		return fmt.Errorf("保存桥接器配置失败: %w", err)
	}
	return nil
}

func saveBridge(in settingsInput) error {
	if err := updateBridgeConfig(in); err != nil {
		return err
	}
	return restartUnit("ufi-bridge")
}

func webSettingsView() M {
	return M{
		"serve_name":       read(serveNamePath),
		"tailnet_hostname": read(tailnetHostnamePath),
	}
}

func validServeName(name string) bool {
	if name == "" {
		return true
	}
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func updateWebConfig(in settingsInput) error {
	serve := strings.TrimSpace(in.ServeName)
	host := strings.TrimSpace(in.TailnetHostname)
	if serve != "" && !validServeName(serve) {
		return errors.New("Tailscale Serve 域名格式无效")
	}
	if host != "" && !hostLabelPattern.MatchString(host) {
		return errors.New("Tailscale 登录主机名格式无效")
	}
	if err := writeFileAtomic(serveNamePath, textWithNewline(serve), 0o600); err != nil {
		return fmt.Errorf("保存 Tailscale Serve 域名失败: %w", err)
	}
	if err := writeFileAtomic(tailnetHostnamePath, textWithNewline(host), 0o600); err != nil {
		return fmt.Errorf("保存 Tailscale 主机名失败: %w", err)
	}
	serveName.Store(serve)
	return nil
}

func saveWeb(in settingsInput) error {
	return updateWebConfig(in)
}

func readCellPref() string {
	pref := read(cellPrefPath)
	if pref == "volte" || pref == "vowifi" {
		return pref
	}
	return ""
}

func saveCellPref(pref string) error {
	if pref != "volte" && pref != "vowifi" {
		return errors.New("接入偏好无效")
	}
	return writeFileAtomic(cellPrefPath, textWithNewline(pref), 0o600)
}

func currentTimezone() string {
	if out, err := run(2, "/usr/bin/timedatectl", "show", "-p", "Timezone", "--value"); err == nil {
		return strings.TrimSpace(out)
	}
	return ""
}

func currentNTP() bool {
	if out, err := run(2, "/usr/bin/timedatectl", "show", "-p", "NTP", "--value"); err == nil {
		return strings.TrimSpace(out) == "yes"
	}
	return false
}

func parseTimezones(out string) []string {
	var list []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		tz := strings.TrimSpace(line)
		if tz == "" || !timezonePattern.MatchString(tz) || strings.Contains(tz, "..") || seen[tz] {
			continue
		}
		seen[tz] = true
		list = append(list, tz)
	}
	return list
}

func timezoneList() []string {
	out, err := run(3, "/usr/bin/timedatectl", "list-timezones")
	if err != nil {
		return nil
	}
	return parseTimezones(out)
}

func systemSettingsView() M {
	host, _ := os.Hostname()
	tz := currentTimezone()
	zones := timezoneList()
	found := false
	for _, zone := range zones {
		if zone == tz {
			found = true
			break
		}
	}
	if tz != "" && !found {
		zones = append([]string{tz}, zones...)
	}
	return M{
		"hostname":  host,
		"timezone":  tz,
		"timezones": zones,
		"ntp":       currentNTP(),
		"time_sync": exists("/run/systemd/timesync/synchronized"),
		"fixed": M{
			"hub_addr":      bridgeDefaultHubAddr,
			"data_dir":      "/srv/node-data/telrio",
			"hub_env":       bridgeDefaultHubEnv,
			"bridge_socket": bridgeDefaultSocket,
			"led_status":    "/run/ufi-led/status",
			"led_live":      "/run/ufi-led/live.json",
			"watchdog":      "60 秒 × 3 次异常 / 10 分钟冷却",
		},
	}
}

func validTimezone(tz string) bool {
	if !timezonePattern.MatchString(tz) || strings.Contains(tz, "..") {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

func saveSystem(in settingsInput) error {
	tz := strings.TrimSpace(in.Timezone)
	if !validTimezone(tz) {
		return errors.New("未知时区或格式无效")
	}
	if currentTimezone() != tz {
		if _, err := run(5, "/usr/bin/timedatectl", "set-timezone", tz); err != nil {
			return errors.New("设置时区失败，请确认 timedatectl 可用")
		}
	}
	if in.NTP != nil && currentNTP() != *in.NTP {
		value := "no"
		if *in.NTP {
			value = "yes"
		}
		if _, err := run(5, "/usr/bin/timedatectl", "set-ntp", value); err != nil {
			return errors.New("设置 NTP 对时失败，请确认 timedatectl 可用")
		}
	}
	return nil
}

func restartUnit(unit string) error {
	if _, err := run(12, "/usr/bin/systemctl", "--no-block", "restart", unit+".service"); err != nil {
		return errors.New("配置已保存，但服务重启提交失败")
	}
	system.clear()
	return nil
}

func textWithNewline(value string) []byte {
	if value == "" {
		return []byte{}
	}
	return []byte(value + "\n")
}

func writeJSONFile(path string, value any, mode os.FileMode) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), mode)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ufi-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
