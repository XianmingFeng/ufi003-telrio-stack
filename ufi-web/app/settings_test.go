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
	in.AddKeys = []string{"secret-key-1234"}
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
	if saved.DeviceKey != "" || len(saved.DeviceKeys) != 1 || saved.DeviceKeys[0] != "secret-key-1234" || saved.Group != "短信" || saved.PollMS != 1000 || !saved.IncludeSender || saved.IncludeLine {
		t.Fatalf("saved config %+v", saved)
	}
	view = barkSettingsView()
	if view["configured"] != true || view["keys"] != 1 {
		t.Fatalf("configured view %+v", view)
	}
	for _, secretKey := range []string{"device_key", "device_keys", "add_keys", "remove_keys"} {
		if _, leaked := view[secretKey]; leaked {
			t.Fatalf("view leaked %s", secretKey)
		}
	}
	items, ok := view["key_items"].([]M)
	if !ok || len(items) != 1 {
		t.Fatalf("key items %+v", view["key_items"])
	}
	if items[0]["masked"] != "secr••••••••1234" {
		t.Fatalf("masked key %q", items[0]["masked"])
	}
	rendered, _ := json.Marshal(view)
	if strings.Contains(string(rendered), "secret-key-1234") {
		t.Fatalf("view leaked full key: %s", rendered)
	}

	// Saving without add/remove preserves the stored keys.
	in = base
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	if keys := effectiveBarkKeys(barkConfig{}); len(keys) != 0 {
		t.Fatal("empty config should have no keys")
	}
	view = barkSettingsView()
	if view["keys"] != 1 {
		t.Fatalf("blank form should preserve keys: %+v", view)
	}

	// Add two keys, then remove one by id.
	in = base
	in.AddKeys = []string{" key-1 ", "key-2", "key-1", "secret-key-1234"}
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	if keys := effectiveBarkKeys(mustLoadBark(t)); len(keys) != 3 {
		t.Fatalf("add keys got %v", keys)
	}
	items = barkSettingsView()["key_items"].([]M)
	removeID := ""
	for _, item := range items {
		if item["masked"] == "ke••••••••-2" {
			removeID = item["id"].(string)
		}
	}
	if removeID == "" {
		t.Fatalf("masked key-2 not found: %+v", items)
	}
	in = base
	in.RemoveKeys = []string{removeID}
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	keys := effectiveBarkKeys(mustLoadBark(t))
	if len(keys) != 2 || keys[0] == "key-2" || keys[1] == "key-2" {
		t.Fatalf("selective remove got %v", keys)
	}
	// Clear all removes every key.
	in = base
	in.ClearKeys = true
	if err := updateBarkConfig(in); err != nil {
		t.Fatal(err)
	}
	if keys := effectiveBarkKeys(mustLoadBark(t)); len(keys) != 0 {
		t.Fatalf("clear keys got %v", keys)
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

func mustLoadBark(t *testing.T) barkConfig {
	t.Helper()
	cfg, err := loadBarkConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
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

func TestCellPreferenceFile(t *testing.T) {
	dir := t.TempDir()
	oldPath := cellPrefPath
	cellPrefPath = filepath.Join(dir, "cell-pref")
	t.Cleanup(func() { cellPrefPath = oldPath })
	if readCellPref() != "" {
		t.Fatal("missing pref should be empty")
	}
	if err := saveCellPref("volte"); err != nil {
		t.Fatal(err)
	}
	if got := readCellPref(); got != "volte" {
		t.Fatalf("pref %q", got)
	}
	if err := saveCellPref("vowifi"); err != nil {
		t.Fatal(err)
	}
	if got := readCellPref(); got != "vowifi" {
		t.Fatalf("pref %q", got)
	}
	if err := saveCellPref("off"); err == nil {
		t.Fatal("invalid pref accepted")
	}
	info, err := os.Stat(cellPrefPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
}
