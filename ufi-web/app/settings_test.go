package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBarkSettingsUpdateAndSecrets(t *testing.T) {
	dir := t.TempDir()
	oldPath := barkConfigPath
	barkConfigPath = filepath.Join(dir, "config.json")
	t.Cleanup(func() { barkConfigPath = oldPath })

	view := barkSettingsView()
	if view["configured"] != false || view["keys"] != 0 {
		t.Fatalf("empty bark view: %+v", view)
	}
	yes, no := true, false
	base := settingsInput{
		Section:       "bark",
		Server:        "https://api.day.app",
		Group:         "短信",
		Level:         "timeSensitive",
		Title:         "新短信",
		IncludeSender: &yes,
		IncludeLine:   &no,
		SMSFile:       "/srv/node-data/telrio/node/sms.jsonl",
		StateFile:     "/var/lib/ufi-bark/state.json",
		BridgeSocket:  "/run/ufi-bridge/hub.sock",
		PollMS:        1000,
		TimeoutSec:    10,
		RetryMaxSec:   60,
		MaxPending:    100,
		MaxSeen:       2000,
	}
	in := base
	in.DeviceKey = "secret-key"
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(barkConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %o, want 600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(barkConfigPath)
	var saved barkConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.DeviceKey != "secret-key" || saved.Group != "短信" || saved.PollMS != 1000 || !saved.IncludeSender || saved.IncludeLine {
		t.Fatalf("saved config %+v", saved)
	}
	view = barkSettingsView()
	if view["configured"] != true || view["keys"] != 1 {
		t.Fatalf("configured view %+v", view)
	}
	for _, secretKey := range []string{"device_key", "device_keys"} {
		if _, leaked := view[secretKey]; leaked {
			t.Fatalf("view leaked %s", secretKey)
		}
	}

	// Blank key inputs preserve the stored key.
	in = base
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(barkConfigPath)
	_ = json.Unmarshal(raw, &saved)
	if saved.DeviceKey != "secret-key" {
		t.Fatalf("blank key should preserve secret: %+v", saved)
	}

	// Multi-key input replaces the single key.
	in = base
	in.DeviceKeys = []string{" key-1 ", "key-2", ""}
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(barkConfigPath)
	_ = json.Unmarshal(raw, &saved)
	if saved.DeviceKey != "" || len(saved.DeviceKeys) != 2 || saved.DeviceKeys[0] != "key-1" {
		t.Fatalf("multi-key save %+v", saved)
	}
	if v := barkSettingsView(); v["keys"] != 2 {
		t.Fatalf("multi-key view %+v", v)
	}

	// Clear checkbox removes all keys.
	in = base
	in.ClearKeys = true
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(barkConfigPath)
	_ = json.Unmarshal(raw, &saved)
	if saved.DeviceKey != "" || len(saved.DeviceKeys) != 0 {
		t.Fatalf("clear keys %+v", saved)
	}

	for _, bad := range []settingsInput{
		func() settingsInput { v := base; v.Server = "ftp://example.com"; return v }(),
		func() settingsInput { v := base; v.Level = "loud"; return v }(),
		func() settingsInput { v := base; v.PollMS = 50; return v }(),
		func() settingsInput { v := base; v.BridgeSocket = "relative.sock"; return v }(),
	} {
		if err := updateBarkConfig(bad); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
}

func TestBridgeSettingsUpdatePreservesOtherFields(t *testing.T) {
	dir := t.TempDir()
	oldPath := bridgeConfigPath
	bridgeConfigPath = filepath.Join(dir, "config.json")
	t.Cleanup(func() { bridgeConfigPath = oldPath })
	if err := os.WriteFile(bridgeConfigPath, []byte(`{"socket":"/custom/hub.sock","client_name":"Old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updateBridgeConfig(settingsInput{ClientName: "UFI003 Lab Bridge", ReconnectSecs: 5}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(bridgeConfigPath)
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file["socket"] != "/custom/hub.sock" || file["client_name"] != "UFI003 Lab Bridge" || file["reconnect_secs"] != float64(5) {
		t.Fatalf("bridge config %+v", file)
	}
	view := bridgeSettingsView()
	if view["socket"] != "/custom/hub.sock" || view["client_name"] != "UFI003 Lab Bridge" || view["reconnect_secs"] != 5 {
		t.Fatalf("bridge view %+v", view)
	}
	if err := updateBridgeConfig(settingsInput{ClientName: "", ReconnectSecs: 5}); err == nil {
		t.Fatal("empty client name should fail")
	}
	if err := updateBridgeConfig(settingsInput{ClientName: "x", ReconnectSecs: 0}); err == nil {
		t.Fatal("zero reconnect should fail")
	}
}

func TestWebSettingsUpdateAndValidation(t *testing.T) {
	dir := t.TempDir()
	oldServe, oldHost := serveNamePath, tailnetHostnamePath
	serveNamePath = filepath.Join(dir, "serve-name")
	tailnetHostnamePath = filepath.Join(dir, "tailnet-hostname")
	t.Cleanup(func() {
		serveNamePath = oldServe
		tailnetHostnamePath = oldHost
	})

	if err := updateWebConfig(settingsInput{ServeName: "node-1.tailnet-name.ts.net", TailnetHostname: "example-host"}); err != nil {
		t.Fatal(err)
	}
	if got := read(serveNamePath); got != "node-1.tailnet-name.ts.net" {
		t.Fatalf("serve name %q", got)
	}
	if got := read(tailnetHostnamePath); got != "example-host" {
		t.Fatalf("tailnet hostname %q", got)
	}
	if currentServeName() != "node-1.tailnet-name.ts.net" {
		t.Fatalf("in-memory serve name %q", currentServeName())
	}
	if err := updateWebConfig(settingsInput{ServeName: "bad host name", TailnetHostname: "ok"}); err == nil {
		t.Fatal("invalid serve name should fail")
	}
	if err := updateWebConfig(settingsInput{ServeName: "ok.example", TailnetHostname: "-bad-"}); err == nil {
		t.Fatal("invalid tailnet hostname should fail")
	}
	if err := updateWebConfig(settingsInput{ServeName: "", TailnetHostname: ""}); err != nil {
		t.Fatalf("empty values should be allowed: %v", err)
	}
	if currentServeName() != "" || read(tailnetHostnamePath) != "" {
		t.Fatal("empty values not written")
	}
}

func TestTimezoneAndHostnameValidation(t *testing.T) {
	if !validTimezone("Etc/UTC") || !validTimezone("Asia/Shanghai") || !validTimezone("Asia/Hong_Kong") {
		t.Fatal("known timezones rejected")
	}
	for _, bad := range []string{"", "../etc/passwd", "Mars/Olympus", "UTC;rm", "Asia/Shanghai\n"} {
		if validTimezone(bad) {
			t.Fatalf("bad timezone accepted: %q", bad)
		}
	}
	if !validServeName("node-1.tailnet-name.ts.net") || !validServeName("") {
		t.Fatal("valid serve name rejected")
	}
	for _, bad := range []string{"-bad.example", "bad..example", "bad host", strings.Repeat("a", 64) + ".example"} {
		if validServeName(bad) {
			t.Fatalf("bad serve name accepted: %q", bad)
		}
	}
}

func TestParseTimezones(t *testing.T) {
	got := parseTimezones("Etc/UTC\nAsia/Shanghai\n\nAsia/Shanghai\nbad zone\n../etc/passwd\nAsia/Hong_Kong\n")
	if len(got) != 3 || got[0] != "Etc/UTC" || got[1] != "Asia/Shanghai" || got[2] != "Asia/Hong_Kong" {
		t.Fatalf("timezones %v", got)
	}
}
