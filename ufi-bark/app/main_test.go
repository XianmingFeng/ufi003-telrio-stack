package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type pushCall struct {
	Title, Subtitle, Body string
}

type fakePusher struct {
	mu    sync.Mutex
	calls []pushCall
	err   error
}

func (f *fakePusher) Push(_ context.Context, title, subtitle, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, pushCall{title, subtitle, body})
	return f.err
}

func (f *fakePusher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.SMSFile = filepath.Join(dir, "sms.jsonl")
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.MaxSeen = 10
	cfg.MaxPending = 10
	cfg.RetryMaxSec = 60
	return cfg
}

func sms(id, direction, peer, text string, ts int64) SmsRecord {
	return SmsRecord{
		RemoteID: id, LineICCID: "0000000000000000000", LineNumber: "",
		LineLabel: "示例卡", Direction: direction, PeerNumber: peer, Text: text, TimestampSec: ts,
	}
}

func appendRecord(t *testing.T, path string, rec SmsRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestConfigDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{"device_key":" test-key ","server":"https://api.day.app/","level":"timeSensitive","sms_file":"` + filepath.Join(dir, "sms.jsonl") + `","state_file":"` + filepath.Join(dir, "state.json") + `"}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DeviceKey != "test-key" || !cfg.configured() || !cfg.IncludeSender || cfg.Group != defaultGroup || cfg.Title != defaultTitle {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.endpoint() != "https://api.day.app/push" {
		t.Fatalf("endpoint %q", cfg.endpoint())
	}
	if cfg.PollMS != 1000 || cfg.TimeoutSec != 10 || cfg.RetryMaxSec != 60 || cfg.MaxPending != 100 || cfg.MaxSeen != 2000 {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if cfg.BridgeSocket != defaultBridgeSocket {
		t.Fatalf("bridge default not applied: %q", cfg.BridgeSocket)
	}

	// Empty key is allowed: the daemon idles until the user fills it in.
	if err := os.WriteFile(path, []byte(`{"device_key":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.configured() {
		t.Fatal("empty key should be unconfigured")
	}
	if err := os.WriteFile(path, []byte(`{"device_key":"k","bridge_socket":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BridgeSocket != "" {
		t.Fatalf("bridge should be disabled by empty bridge_socket, got %q", cfg.BridgeSocket)
	}

	for _, bad := range []string{
		`{"device_key":"k","server":"ftp://example.com"}`,
		`{"device_key":"k","level":"wrong"}`,
		`{bad json`,
	} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}

func TestEndpointAndKeys(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server = "https://api.day.app/push/"
	if got := cfg.endpoint(); got != "https://api.day.app/push" {
		t.Fatalf("endpoint %q", got)
	}
	cfg.DeviceKey = "one"
	if got := cfg.keys(); len(got) != 1 || got[0] != "one" {
		t.Fatalf("keys %v", got)
	}
	cfg.DeviceKeys = []string{"a", "b"}
	if got := cfg.keys(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("keys %v", got)
	}
}

func TestBarkClientPush(t *testing.T) {
	var mu sync.Mutex
	var got map[string]any
	var gotPath, gotMethod, gotCT string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotPath, gotMethod, gotCT = r.URL.Path, r.Method, r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.Server = server.URL
	cfg.DeviceKey = "test-key"
	cfg.Group = "通知组"
	cfg.Level = "timeSensitive"
	cfg.Sound = "bell"
	client := NewBarkClient(cfg)
	ctx := context.Background()
	if err := client.Push(ctx, "标题", "副标题", "短信正文\n第二行"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/push" || !strings.HasPrefix(gotCT, "application/json") {
		t.Fatalf("request method=%s path=%s ct=%s", gotMethod, gotPath, gotCT)
	}
	if got["device_key"] != "test-key" || got["title"] != "标题" || got["subtitle"] != "副标题" || got["body"] != "短信正文\n第二行" {
		t.Fatalf("payload %v", got)
	}
	if got["group"] != "通知组" || got["level"] != "timeSensitive" || got["sound"] != "bell" || got["isArchive"] != float64(1) {
		t.Fatalf("options %v", got)
	}

	// Multiple keys use device_keys.
	got = nil
	cfg.DeviceKey = ""
	cfg.DeviceKeys = []string{"k1", "k2"}
	client = NewBarkClient(cfg)
	if err := client.Push(ctx, "t", "", "b"); err != nil {
		t.Fatal(err)
	}
	if keys, ok := got["device_keys"].([]any); !ok || len(keys) != 2 || got["device_key"] != nil {
		t.Fatalf("multi-key payload %v", got)
	}

	// HTTP errors and Bark business errors are reported.
	for _, tc := range []struct {
		status int
		body   string
	}{
		{400, `{"code":400,"message":"bad key"}`},
		{200, `{"code":400,"message":"invalid device_key"}`},
		{500, `upstream error`},
	} {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		cfg.Server = bad.URL
		client = NewBarkClient(cfg)
		if err := client.Push(ctx, "t", "", "b"); err == nil {
			bad.Close()
			t.Fatalf("expected push error for %d %s", tc.status, tc.body)
		}
		bad.Close()
	}
}

func TestMakeNotification(t *testing.T) {
	cfg := DefaultConfig()
	title, subtitle, body := makeNotification(sms("1", "in", "+10000000001", "验证码 123456", 10), cfg)
	if title != "新短信 · +10000000001" || subtitle != "" || body != "验证码 123456" {
		t.Fatalf("got %q %q %q", title, subtitle, body)
	}
	cfg.IncludeSender = false
	cfg.IncludeLine = true
	cfg.Title = "SMS"
	rec := sms("2", "in", "+10000000002", "hello", 11)
	rec.LineLabel = "示例卡"
	title, subtitle, body = makeNotification(rec, cfg)
	if title != "SMS" || subtitle != "示例卡" || body != "hello" {
		t.Fatalf("got %q %q %q", title, subtitle, body)
	}
	rec.Text = "   "
	_, _, body = makeNotification(rec, cfg)
	if body != "（空短信）" {
		t.Fatalf("empty body fallback %q", body)
	}
}

func TestRunnerBaselinePushAndDedupe(t *testing.T) {
	cfg := testConfig(t)
	appendRecord(t, cfg.SMSFile, sms("100_1", "in", "+10000000001", "旧短信", 100))
	appendRecord(t, cfg.SMSFile, sms("100_2", "out", "+10000000002", "已发短信", 101))
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := r.Step(ctx, time.Unix(1000, 0))
	if err != nil || res.Queued != 0 || res.Sent != 0 || fake.count() != 0 {
		t.Fatalf("baseline should not push: res=%+v err=%v calls=%d", res, err, fake.count())
	}
	if len(r.State().Seen) != 2 {
		t.Fatalf("seen %v", r.State().Seen)
	}

	appendRecord(t, cfg.SMSFile, sms("100_3", "in", "+10000000001", "新短信内容", 102))
	res, err = r.Step(ctx, time.Unix(1001, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || res.Failed != 0 {
		t.Fatalf("new SMS: res=%+v err=%v", res, err)
	}
	if fake.count() != 1 || fake.calls[0].Title != "新短信 · +10000000001" || fake.calls[0].Body != "新短信内容" {
		t.Fatalf("calls %+v", fake.calls)
	}
	if len(r.State().Pending) != 0 {
		t.Fatalf("pending %+v", r.State().Pending)
	}

	// Duplicate line and outgoing SMS are not pushed.
	appendRecord(t, cfg.SMSFile, sms("100_3", "in", "+10000000001", "新短信内容", 102))
	appendRecord(t, cfg.SMSFile, sms("100_4", "out", "+10000000002", "发出", 103))
	res, err = r.Step(ctx, time.Unix(1002, 0))
	if err != nil || res.Queued != 0 || fake.count() != 1 {
		t.Fatalf("duplicate/outgoing: res=%+v calls=%d", res, fake.count())
	}

	// A new process reloads persisted state and still deduplicates.
	r2, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	appendRecord(t, cfg.SMSFile, sms("100_3", "in", "+10000000001", "新短信内容", 102))
	appendRecord(t, cfg.SMSFile, sms("100_5", "in", "+10000000003", "重启后的新短信", 104))
	res, err = r2.Step(ctx, time.Unix(1003, 0))
	if err != nil || res.Queued != 1 || fake.count() != 2 || fake.calls[1].Body != "重启后的新短信" {
		t.Fatalf("restart: res=%+v calls=%+v", res, fake.calls)
	}
}

func TestRunnerRewriteAndTruncate(t *testing.T) {
	cfg := testConfig(t)
	appendRecord(t, cfg.SMSFile, sms("200_1", "in", "+10000000001", "一", 200))
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := r.Step(ctx, time.Unix(2000, 0)); err != nil {
		t.Fatal(err)
	}
	appendRecord(t, cfg.SMSFile, sms("200_2", "in", "+10000000001", "二", 201))
	if _, err := r.Step(ctx, time.Unix(2001, 0)); err != nil {
		t.Fatal(err)
	}
	if fake.count() != 1 {
		t.Fatalf("calls %d", fake.count())
	}

	// Node rewrites the log atomically (new inode) with an old record plus a new one.
	tmp := cfg.SMSFile + ".new"
	_ = os.Remove(tmp)
	appendRecord(t, tmp, sms("200_2", "in", "+10000000001", "二", 201))
	appendRecord(t, tmp, sms("200_3", "in", "+10000000001", "三", 202))
	if err := os.Rename(tmp, cfg.SMSFile); err != nil {
		t.Fatal(err)
	}
	res, err := r.Step(ctx, time.Unix(2002, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 2 || fake.calls[1].Body != "三" {
		t.Fatalf("rewrite: res=%+v calls=%+v err=%v", res, fake.calls, err)
	}
}

func TestRunnerFailureBackoffAndRecovery(t *testing.T) {
	cfg := testConfig(t)
	if err := os.WriteFile(cfg.SMSFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakePusher{err: errors.New("network down")}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := r.Step(ctx, time.Unix(3000, 0)); err != nil {
		t.Fatal(err)
	}
	appendRecord(t, cfg.SMSFile, sms("300_1", "in", "+10000000001", "重试短信", 300))
	res, err := r.Step(ctx, time.Unix(3001, 0))
	if err != nil || res.Queued != 1 || res.Sent != 0 || res.Failed != 1 || !res.PushFailed {
		t.Fatalf("first failure: res=%+v err=%v", res, err)
	}
	if len(r.State().Pending) != 1 || r.State().Pending[0].Attempts != 1 || r.State().Pending[0].NextTry != 3003 {
		t.Fatalf("pending %+v", r.State().Pending)
	}
	// Before NextTry: no retry.
	res, err = r.Step(ctx, time.Unix(3002, 0))
	if err != nil || res.Failed != 0 || fake.count() != 1 {
		t.Fatalf("cooldown: res=%+v calls=%d", res, fake.count())
	}
	fake.err = nil
	res, err = r.Step(ctx, time.Unix(3003, 0))
	if err != nil || res.Sent != 1 || res.Failed != 0 || len(r.State().Pending) != 0 || fake.count() != 2 {
		t.Fatalf("recovery: res=%+v pending=%+v calls=%d", res, r.State().Pending, fake.count())
	}

	// Pending limit drops the oldest.
	cfg2 := testConfig(t)
	cfg2.MaxPending = 2
	_ = os.WriteFile(cfg2.SMSFile, nil, 0o600)
	fake2 := &fakePusher{err: errors.New("down")}
	r2, _ := NewRunner(cfg2, fake2)
	if _, err := r2.Step(ctx, time.Unix(4000, 0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		appendRecord(t, cfg2.SMSFile, sms("400_"+string(rune('0'+i)), "in", "+10000000001", "x", int64(400+i)))
	}
	if _, err := r2.Step(ctx, time.Unix(4005, 0)); err != nil {
		t.Fatal(err)
	}
	if len(r2.State().Pending) != 2 {
		t.Fatalf("pending limit %+v", r2.State().Pending)
	}
	if r2.State().Pending[0].Body != "x" || r2.State().Pending[1].Body != "x" {
		t.Fatal("unexpected pending")
	}
}

func TestRunnerMissingFileThenCreated(t *testing.T) {
	cfg := testConfig(t)
	if err := os.WriteFile(cfg.SMSFile+".dummy", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := r.Step(ctx, time.Unix(5000, 0))
	if err != nil || res.Queued != 0 {
		t.Fatalf("missing file: res=%+v err=%v", res, err)
	}
	appendRecord(t, cfg.SMSFile, sms("500_1", "in", "+10000000001", "第一条", 500))
	res, err = r.Step(ctx, time.Unix(5001, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 1 {
		t.Fatalf("created file: res=%+v err=%v calls=%d", res, err, fake.count())
	}
}

func TestRunnerPartialLine(t *testing.T) {
	cfg := testConfig(t)
	if err := os.WriteFile(cfg.SMSFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := r.Step(ctx, time.Unix(6000, 0)); err != nil {
		t.Fatal(err)
	}
	rec := sms("600_1", "in", "+10000000001", "半行", 600)
	b, _ := json.Marshal(rec)
	f, _ := os.OpenFile(cfg.SMSFile, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.Write(b[:len(b)/2])
	_ = f.Close()
	res, err := r.Step(ctx, time.Unix(6001, 0))
	if err != nil || res.Queued != 0 || fake.count() != 0 {
		t.Fatalf("partial line should not push: res=%+v err=%v", res, err)
	}
	f, _ = os.OpenFile(cfg.SMSFile, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.Write(append(b[len(b)/2:], '\n'))
	_ = f.Close()
	res, err = r.Step(ctx, time.Unix(6002, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 1 {
		t.Fatalf("completed line: res=%+v err=%v calls=%d", res, err, fake.count())
	}
}

func TestBridgeRecordsFilteredByDeviceID(t *testing.T) {
	cfg := testConfig(t)
	cfg.DeviceID = "node-a"
	if err := os.WriteFile(cfg.SMSFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	other := sms("900_1", "in", "+10000000001", "其他节点", 900)
	other.DeviceID = "node-b"
	own := sms("900_2", "in", "+10000000001", "本节点", 901)
	own.DeviceID = "node-a"
	legacy := sms("900_3", "in", "+10000000001", "无设备标识", 902)
	res, err := r.StepBridge(context.Background(), []SmsRecord{other, own, legacy}, time.Unix(9010, 0))
	if err != nil || res.Queued != 2 || res.Sent != 2 || fake.count() != 2 {
		t.Fatalf("filtered bridge batch: res=%+v err=%v calls=%d", res, err, fake.count())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, call := range fake.calls {
		if call.Body == "其他节点" {
			t.Fatal("record from another device was pushed")
		}
	}
}

func TestDeviceIDDefaultsToHostname(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"device_key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := os.Hostname(); strings.TrimSpace(h) != "" && cfg.DeviceID != strings.TrimSpace(h) {
		t.Fatalf("device id %q, want hostname %q", cfg.DeviceID, strings.TrimSpace(h))
	}
	if err := os.WriteFile(path, []byte(`{"device_key":"k","device_id":" ufi004 "}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil || cfg.DeviceID != "ufi004" {
		t.Fatalf("configured device id: %+v err=%v", cfg, err)
	}
}
