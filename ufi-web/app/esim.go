package main

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"
)

const (
	esimDialTimeout    = 3 * time.Second
	esimStatusTimeout  = 3 * time.Second
	esimCommandTimeout = 330 * time.Second
	esimMaxBody        = 8192
)

type esimRequest struct {
	Action           string `json:"action"`
	SMDP             string `json:"smdp"`
	ActivationCode   string `json:"activation_code"`
	ConfirmationCode string `json:"confirmation_code"`
	ExpectedEID      string `json:"expected_eid"`
	ExpectedICCID    string `json:"expected_iccid"`
	ICCID            string `json:"iccid"`
	Nickname         string `json:"nickname"`
}

type esimProfile struct {
	ICCID       string `json:"iccid"`
	Name        string `json:"name"`
	Nickname    string `json:"nickname"`
	DefaultName string `json:"default_name"`
	Provider    string `json:"provider"`
	Number      string `json:"number"`
	Enabled     bool   `json:"enabled"`
}

type esimInstall struct {
	SMDP      string `json:"smdp"`
	ICCID     string `json:"iccid"`
	Stage     string `json:"stage"`
	StepDone  int    `json:"step_done"`
	StepTotal int    `json:"step_total"`
}

type esimSnapshot struct {
	Connected bool `json:"connected"`
	Replaced  bool `json:"replaced"`
	State     *struct {
		Devices []json.RawMessage `json:"devices"`
	} `json:"state"`
}

type esimDevice struct {
	DeviceID    string       `json:"device_id"`
	Online      bool         `json:"online"`
	CardSlot    esimCardSlot `json:"card_slot"`
	EsimInstall *esimInstall `json:"esim_install"`
	ActiveCalls []struct {
		Phase string `json:"phase"`
	} `json:"active_calls"`
}

type esimCardSlot struct {
	State       string        `json:"state"`
	EID         string        `json:"eid"`
	ActiveICCID string        `json:"active_iccid"`
	Profiles    []esimProfile `json:"profiles"`
}

func emptyEsimView(connected bool) M {
	return M{
		"connected":    connected,
		"replaced":     false,
		"device":       "",
		"online":       false,
		"slot":         "",
		"eid":          "",
		"active_iccid": "",
		"profiles":     []M{},
		"install":      nil,
		"calls":        false,
	}
}

// esimView reads the current snapshot from ufi-bridge and normalizes the eUICC part of the
// target device for the web panel.
func esimView() M {
	conn, e := net.DialTimeout("unix", bridgeSocket, esimDialTimeout)
	if e != nil {
		return emptyEsimView(false)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(esimStatusTimeout))
	if _, e = conn.Write([]byte(`{"v":1,"op":"status"}` + "\n")); e != nil {
		return emptyEsimView(false)
	}
	var snap esimSnapshot
	if e = json.NewDecoder(conn).Decode(&snap); e != nil {
		return emptyEsimView(false)
	}
	out := emptyEsimView(snap.Connected)
	out["replaced"] = snap.Replaced
	if snap.State == nil || len(snap.State.Devices) == 0 {
		return out
	}
	dev := pickEsimDevice(snap.State.Devices)
	if dev == nil {
		return out
	}
	out["device"] = dev.DeviceID
	out["online"] = dev.Online
	out["slot"] = dev.CardSlot.State
	out["eid"] = dev.CardSlot.EID
	out["active_iccid"] = dev.CardSlot.ActiveICCID
	profiles := make([]M, 0, len(dev.CardSlot.Profiles))
	for _, p := range dev.CardSlot.Profiles {
		profiles = append(profiles, M{
			"iccid":        p.ICCID,
			"name":         p.Name,
			"nickname":     p.Nickname,
			"default_name": p.DefaultName,
			"provider":     p.Provider,
			"number":       p.Number,
			"enabled":      p.Enabled,
		})
	}
	out["profiles"] = profiles
	if dev.EsimInstall != nil {
		out["install"] = M{
			"smdp":       dev.EsimInstall.SMDP,
			"iccid":      dev.EsimInstall.ICCID,
			"stage":      dev.EsimInstall.Stage,
			"step_done":  dev.EsimInstall.StepDone,
			"step_total": dev.EsimInstall.StepTotal,
		}
	}
	for _, call := range dev.ActiveCalls {
		if call.Phase != "ended" {
			out["calls"] = true
			break
		}
	}
	return out
}

func pickEsimDevice(raws []json.RawMessage) *esimDevice {
	host := read("/proc/sys/kernel/hostname")
	var first, euicc *esimDevice
	for _, raw := range raws {
		var d esimDevice
		if json.Unmarshal(raw, &d) != nil || d.DeviceID == "" {
			continue
		}
		if host != "" && d.DeviceID == host {
			return &d
		}
		if first == nil {
			first = &d
		}
		if euicc == nil && d.CardSlot.State == "euicc" {
			euicc = &d
		}
	}
	if euicc != nil {
		return euicc
	}
	return first
}

// composeActivationCode mirrors the Rust ActivationCode::parse_manual rules: a complete
// LPA:1$... string in either field wins; otherwise the SM-DP+ host and matching ID fields
// are joined into LPA:1$<smdp>$<code>.
func composeActivationCode(smdpField, codeField string) (string, bool) {
	smdpField = strings.TrimSpace(smdpField)
	codeField = strings.TrimSpace(codeField)
	if splitLPA(smdpField) != nil {
		return smdpField, true
	}
	if parts := splitLPA(codeField); parts != nil {
		if smdpField == "" || strings.EqualFold(stripURLWrapper(smdpField), stripURLWrapper(parts[0])) {
			return codeField, true
		}
	}
	smdp := stripURLWrapper(smdpField)
	if smdp == "" || codeField == "" {
		return "", false
	}
	return "LPA:1$" + smdp + "$" + codeField, true
}

func hasLPAPrefix(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return len(trimmed) >= 4 && strings.EqualFold(trimmed[:4], "lpa:")
}

func stripURLWrapper(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 8 && strings.EqualFold(trimmed[:8], "https://") {
		trimmed = trimmed[8:]
	} else if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "http://") {
		trimmed = trimmed[7:]
	}
	return strings.TrimSpace(strings.TrimRight(trimmed, "/"))
}

// splitLPA returns [smdp, tail] when raw begins with an LPA:1$ / 1$ activation code.
func splitLPA(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if hasLPAPrefix(trimmed) {
		trimmed = strings.TrimSpace(trimmed[4:])
	}
	if !strings.HasPrefix(trimmed, "1$") {
		return nil
	}
	rest := trimmed[2:]
	smdp, tail, ok := strings.Cut(rest, "$")
	if !ok {
		return nil
	}
	smdp = stripURLWrapper(smdp)
	if smdp == "" {
		return nil
	}
	return []string{smdp, strings.TrimSpace(tail)}
}

func esimAction(in esimRequest) (M, error) {
	if !actMu.TryLock() {
		return nil, errors.New("另一操作正在执行")
	}
	defer actMu.Unlock()
	action := strings.TrimSpace(in.Action)
	cmd := M{"v": 1, "op": "command", "id": 1, "name": "esim", "action": action}
	switch action {
	case "preview":
		code, ok := composeActivationCode(in.SMDP, in.ActivationCode)
		if !ok {
			return nil, errors.New("激活码无效")
		}
		cmd["activation_code"] = code
	case "install":
		code, ok := composeActivationCode(in.SMDP, in.ActivationCode)
		if !ok {
			return nil, errors.New("激活码无效")
		}
		eid := strings.TrimSpace(in.ExpectedEID)
		iccid := strings.TrimSpace(in.ExpectedICCID)
		if eid == "" {
			return nil, errors.New("EID 无效")
		}
		if iccid == "" {
			return nil, errors.New("ICCID 无效")
		}
		cmd["activation_code"] = code
		cmd["expected_eid"] = eid
		cmd["expected_iccid"] = iccid
		if code := strings.TrimSpace(in.ConfirmationCode); code != "" {
			cmd["confirmation_code"] = code
		}
	case "switch", "delete":
		iccid := strings.TrimSpace(in.ICCID)
		if iccid == "" {
			return nil, errors.New("ICCID 无效")
		}
		cmd["iccid"] = iccid
	case "rename":
		iccid := strings.TrimSpace(in.ICCID)
		if iccid == "" {
			return nil, errors.New("ICCID 无效")
		}
		cmd["iccid"] = iccid
		cmd["nickname"] = strings.TrimSpace(in.Nickname)
	default:
		return nil, bad
	}
	conn, e := net.DialTimeout("unix", bridgeSocket, esimDialTimeout)
	if e != nil {
		return nil, errors.New("Telrio 控制会话未连接")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(esimCommandTimeout))
	body, _ := json.Marshal(cmd)
	if _, e = conn.Write(append(body, '\n')); e != nil {
		return nil, errors.New("未能发送操作")
	}
	var res struct {
		Ok      bool            `json:"ok"`
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Preview json.RawMessage `json:"preview"`
	}
	if e = json.NewDecoder(conn).Decode(&res); e != nil {
		if ne, ok := e.(net.Error); ok && ne.Timeout() {
			return nil, errors.New("等待 eSIM 操作超时")
		}
		return nil, errors.New("eSIM 操作连接中断")
	}
	if !res.Ok {
		return nil, errors.New(esimErrorText(res.Error))
	}
	out := M{"ok": true, "message": res.Message}
	if len(res.Preview) > 0 && string(res.Preview) != "null" {
		out["preview"] = res.Preview
	}
	return out, nil
}

var esimErrors = map[string]string{
	"no_hub_session":               "Telrio 控制会话未连接",
	"hub_disconnected":             "Telrio 控制会话未连接",
	"bridge_gone":                  "Telrio 控制会话未连接",
	"busy":                         "另一操作正在执行",
	"invalid_action":               "参数无效",
	"invalid_activation_code":      "激活码无效",
	"invalid_confirmation_code":    "确认码无效",
	"esim_nickname_too_long":       "备注最长 64 字节",
	"invalid_iccid":                "ICCID 无效",
	"invalid_eid":                  "EID 无效",
	"not_euicc":                    "当前不是 eUICC 卡",
	"sim_not_ready":                "SIM 未就绪",
	"call_active":                  "通话进行中",
	"device_offline":               "Telrio 节点离线",
	"device_busy":                  "Telrio 节点忙",
	"timeout":                      "操作超时",
	"rejected":                     "eSIM 操作被拒绝",
	"esim_already_installed":       "该 eSIM 已安装",
	"esim_iccid_mismatch":          "运营商返回的 ICCID 不符",
	"confirmation_code_required":   "需要确认码",
	"esim_insufficient_memory":     "eUICC 空间不足",
	"esim_code_refused":            "eUICC 拒绝了激活码",
	"esim_profile_in_use":          "该 eSIM 正在使用",
	"esim_wrong_confirmation_code": "确认码错误",
	"esim_profile_unavailable":     "eSIM 配置不可用",
}

func esimErrorText(code string) string {
	if text, ok := esimErrors[code]; ok {
		return text
	}
	if code = strings.TrimSpace(code); code != "" {
		return code
	}
	return "eSIM 操作失败"
}
