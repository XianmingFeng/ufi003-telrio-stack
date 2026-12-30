package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeBridge struct {
	mu       sync.Mutex
	requests []M
	reply    func(M) string
	path     string
}

func (f *fakeBridge) recorded() []M {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]M{}, f.requests...)
}

func startFakeBridge(t *testing.T, status string, reply func(M) string) *fakeBridge {
	t.Helper()
	path := filepath.Join(os.TempDir(), fmt.Sprintf("ufi-esim-%d-%d.sock", os.Getpid(), time.Now().UnixNano()))
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ln.Close()
		os.Remove(path)
	})
	f := &fakeBridge{reply: reply, path: path}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req M
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				f.mu.Lock()
				f.requests = append(f.requests, req)
				f.mu.Unlock()
				switch req["op"] {
				case "status":
					c.Write([]byte(status + "\n"))
				case "command":
					line := ""
					if f.reply != nil {
						line = f.reply(req)
					}
					c.Write([]byte(line + "\n"))
				}
			}(conn)
		}
	}()
	return f
}

const euiccSnapshot = `{"v":1,"type":"snapshot","connected":true,"replaced":false,"state":{"devices":[` +
	`{"device_id":"other-node","online":true,"card_slot":{"state":"physical","iccid":"8986001"},"active_calls":[]},` +
	`{"device_id":"ufi003","online":true,"card_slot":{"state":"euicc","eid":"89049032000000000000000000000001","active_iccid":"8986000000000000001","profiles":[` +
	`{"iccid":"8986000000000000001","name":"主卡","nickname":"","default_name":"主卡","provider":"Carrier","number":"+10000000001","enabled":true},` +
	`{"iccid":"8986000000000000002","name":"Travel","nickname":"Travel","default_name":"Travel","provider":"Test","number":"","enabled":false}]},` +
	`"esim_install":{"smdp":"smdp.example.com","iccid":"8986000000000000002","stage":"downloading","step_done":12,"step_total":40},"active_calls":[]}]}}`

func TestEsimViewNormalizesEuiccSnapshot(t *testing.T) {
	f := startFakeBridge(t, euiccSnapshot, nil)
	old := bridgeSocket
	bridgeSocket = f.path
	t.Cleanup(func() { bridgeSocket = old })

	view := esimView()
	if view["connected"] != true || view["slot"] != "euicc" || view["device"] != "ufi003" {
		t.Fatalf("view: %+v", view)
	}
	if view["eid"] != "89049032000000000000000000000001" || view["active_iccid"] != "8986000000000000001" {
		t.Fatalf("identity: %+v", view)
	}
	profiles, ok := view["profiles"].([]M)
	if !ok || len(profiles) != 2 {
		t.Fatalf("profiles: %+v", view["profiles"])
	}
	if profiles[0]["name"] != "主卡" || profiles[0]["enabled"] != true || profiles[1]["iccid"] != "8986000000000000002" {
		t.Fatalf("profile content: %+v", profiles)
	}
	install, ok := view["install"].(M)
	if !ok || install["stage"] != "downloading" || install["step_done"] != 12 || install["step_total"] != 40 {
		t.Fatalf("install: %+v", view["install"])
	}
	if view["calls"] != false {
		t.Fatalf("calls: %+v", view)
	}
	req := f.recorded()
	if len(req) != 1 || req[0]["op"] != "status" {
		t.Fatalf("bridge requests: %+v", req)
	}
}

func TestEsimViewPhysicalSlotAndBridgeDown(t *testing.T) {
	physical := `{"v":1,"type":"snapshot","connected":true,"state":{"devices":[{"device_id":"ufi003","online":true,"card_slot":{"state":"physical","iccid":"8986001"},"active_calls":[{"phase":"active"}]}]}}`
	f := startFakeBridge(t, physical, nil)
	old := bridgeSocket
	bridgeSocket = f.path
	t.Cleanup(func() { bridgeSocket = old })

	view := esimView()
	if view["slot"] != "physical" || view["connected"] != true || view["calls"] != true {
		t.Fatalf("physical view: %+v", view)
	}
	if profiles, ok := view["profiles"].([]M); !ok || len(profiles) != 0 {
		t.Fatalf("profiles: %+v", view["profiles"])
	}
	if view["install"] != nil {
		t.Fatalf("install: %+v", view["install"])
	}

	bridgeSocket = filepath.Join(os.TempDir(), fmt.Sprintf("ufi-esim-missing-%d.sock", time.Now().UnixNano()))
	view = esimView()
	if view["connected"] != false || view["slot"] != "" {
		t.Fatalf("missing bridge view: %+v", view)
	}
}

func TestComposeActivationCode(t *testing.T) {
	cases := []struct {
		smdp, code, want string
		ok               bool
	}{
		{"smdp.example.com", "MATCH-1", "LPA:1$smdp.example.com$MATCH-1", true},
		{"https://smdp.example.com/", "MATCH-1$1.3.6.1.4.1$1", "LPA:1$smdp.example.com$MATCH-1$1.3.6.1.4.1$1", true},
		{"", "LPA:1$smdp.example.com$MATCH-1", "LPA:1$smdp.example.com$MATCH-1", true},
		{"rsp.truphone.com", "LPA:1$RSP.Truphone.com$MATCH-1$1.3.6.1$1", "LPA:1$RSP.Truphone.com$MATCH-1$1.3.6.1$1", true},
		{"rsp.truphone.com", "1$rsp.truphone.com$MATCH-1", "1$rsp.truphone.com$MATCH-1", true},
		{"", "", "", false},
		{"", "MATCH-1", "", false},
		{"smdp.example.com", "", "", false},
	}
	for _, c := range cases {
		got, ok := composeActivationCode(c.smdp, c.code)
		if got != c.want || ok != c.ok {
			t.Errorf("composeActivationCode(%q,%q) = %q,%v want %q,%v", c.smdp, c.code, got, ok, c.want, c.ok)
		}
	}
}

func TestEsimActionSendsCommandAndReturnsPreview(t *testing.T) {
	preview := `{"provider":"Carrier","profile_name":"Travel","iccid":"8986000000000000002","confirmation_code_required":true}`
	f := startFakeBridge(t, euiccSnapshot, func(req M) string {
		switch req["action"] {
		case "preview":
			return `{"v":1,"type":"result","id":1,"ok":true,"message":"preview_ready","preview":` + preview + `}`
		case "install":
			return `{"v":1,"type":"result","id":1,"ok":true,"message":"profile_installed"}`
		case "rename":
			return `{"v":1,"type":"result","id":1,"ok":true,"message":"profile_renamed"}`
		case "switch":
			return `{"v":1,"type":"result","id":1,"ok":true,"message":"profile_switched"}`
		case "delete":
			return `{"v":1,"type":"result","id":1,"ok":true,"message":"profile_deleted"}`
		}
		return `{"v":1,"type":"result","id":1,"ok":false,"error":"invalid_action"}`
	})
	old := bridgeSocket
	bridgeSocket = f.path
	t.Cleanup(func() { bridgeSocket = old })

	out, err := esimAction(esimRequest{Action: "preview", SMDP: "smdp.example.com", ActivationCode: " MATCH-1 "})
	if err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["message"] != "preview_ready" {
		t.Fatalf("preview result: %+v", out)
	}
	raw, ok := out["preview"].(json.RawMessage)
	if !ok || string(raw) != preview {
		t.Fatalf("preview payload: %#v", out["preview"])
	}

	if _, err = esimAction(esimRequest{
		Action: "install", ActivationCode: "LPA:1$smdp.example.com$MATCH-1",
		ExpectedEID: "89049032000000000000000000000001", ExpectedICCID: "8986000000000000002",
		ConfirmationCode: " 123456 ",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = esimAction(esimRequest{Action: "rename", ICCID: "8986000000000000002", Nickname: " 新名字 "}); err != nil {
		t.Fatal(err)
	}
	if _, err = esimAction(esimRequest{Action: "switch", ICCID: "8986000000000000002"}); err != nil {
		t.Fatal(err)
	}
	if _, err = esimAction(esimRequest{Action: "delete", ICCID: "8986000000000000002"}); err != nil {
		t.Fatal(err)
	}

	reqs := f.recorded()
	if len(reqs) != 5 {
		t.Fatalf("expected 5 bridge commands, got %d: %+v", len(reqs), reqs)
	}
	for i, r := range reqs {
		if r["op"] != "command" || r["name"] != "esim" {
			t.Fatalf("request %d: %+v", i, r)
		}
	}
	if reqs[0]["action"] != "preview" || reqs[0]["activation_code"] != "LPA:1$smdp.example.com$MATCH-1" {
		t.Fatalf("preview command: %+v", reqs[0])
	}
	if reqs[1]["action"] != "install" || reqs[1]["expected_eid"] != "89049032000000000000000000000001" ||
		reqs[1]["expected_iccid"] != "8986000000000000002" || reqs[1]["confirmation_code"] != "123456" {
		t.Fatalf("install command: %+v", reqs[1])
	}
	if reqs[2]["action"] != "rename" || reqs[2]["iccid"] != "8986000000000000002" || reqs[2]["nickname"] != "新名字" {
		t.Fatalf("rename command: %+v", reqs[2])
	}
	if reqs[3]["action"] != "switch" || reqs[3]["iccid"] != "8986000000000000002" {
		t.Fatalf("switch command: %+v", reqs[3])
	}
	if reqs[4]["action"] != "delete" || reqs[4]["iccid"] != "8986000000000000002" {
		t.Fatalf("delete command: %+v", reqs[4])
	}
}

func TestEsimActionValidatesAndMapsErrors(t *testing.T) {
	f := startFakeBridge(t, euiccSnapshot, func(req M) string {
		switch req["action"] {
		case "switch":
			return `{"v":1,"type":"result","id":1,"ok":false,"error":"not_euicc"}`
		case "preview":
			return `{"v":1,"type":"result","id":1,"ok":false,"error":"SM-DP+ returned 500"}`
		default:
			return `{"v":1,"type":"result","id":1,"ok":false,"error":"call_active"}`
		}
	})
	old := bridgeSocket
	bridgeSocket = f.path
	t.Cleanup(func() { bridgeSocket = old })

	if _, err := esimAction(esimRequest{Action: "preview", ActivationCode: "bad"}); err == nil || err.Error() != "激活码无效" {
		t.Fatalf("preview invalid code: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "install", ActivationCode: "LPA:1$smdp.example.com$M", ExpectedICCID: "1"}); err == nil || err.Error() != "EID 无效" {
		t.Fatalf("install missing eid: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "switch"}); err == nil || err.Error() != "ICCID 无效" {
		t.Fatalf("switch missing iccid: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "enable"}); err == nil || err.Error() != "参数无效" {
		t.Fatalf("unknown action: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "switch", ICCID: "1"}); err == nil || err.Error() != "当前不是 eUICC 卡" {
		t.Fatalf("mapped error: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "preview", ActivationCode: "LPA:1$smdp.example.com$M"}); err == nil || err.Error() != "SM-DP+ returned 500" {
		t.Fatalf("pass-through error: %v", err)
	}
	if _, err := esimAction(esimRequest{Action: "delete", ICCID: "1"}); err == nil || err.Error() != "通话进行中" {
		t.Fatalf("call_active error: %v", err)
	}
	if got := esimErrorText(""); got != "eSIM 操作失败" {
		t.Fatalf("empty error text: %q", got)
	}
}
