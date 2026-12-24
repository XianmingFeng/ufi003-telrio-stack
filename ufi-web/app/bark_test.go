package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBarkStatus(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	st := filepath.Join(dir, "state.json")

	got := barkStatus(cfg, st)
	if got["configured"] != false || got["pending"] != 0 || got["server"] != "https://api.day.app" || got["group"] != "短信" {
		t.Fatalf("missing files: %+v", got)
	}

	rawCfg := `{"device_key":"test-key","device_keys":[],"server":"https://bark.example.com","group":"通知组"}`
	if err := os.WriteFile(cfg, []byte(rawCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	rawState := `{"inode":1,"offset":0,"seen":[],"pending":[{"id":"a"},{"id":"b"}]}`
	if err := os.WriteFile(st, []byte(rawState), 0o600); err != nil {
		t.Fatal(err)
	}
	got = barkStatus(cfg, st)
	if got["configured"] != true || got["keys"] != 1 || got["pending"] != 2 || got["server"] != "https://bark.example.com" || got["group"] != "通知组" {
		t.Fatalf("configured status: %+v", got)
	}
	if _, leaked := got["device_key"]; leaked {
		t.Fatal("device_key must not be exposed")
	}
	if _, leaked := got["device_keys"]; leaked {
		t.Fatal("device_keys must not be exposed")
	}

	if err := os.WriteFile(cfg, []byte(`{"device_key":"","device_keys":["k1","k2"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = barkStatus(cfg, st)
	if got["configured"] != true || got["keys"] != 2 {
		t.Fatalf("multi-key status: %+v", got)
	}

	if err := os.WriteFile(cfg, []byte(`{"device_key":"","device_keys":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got = barkStatus(cfg, st); got["configured"] != false || got["keys"] != 0 {
		t.Fatalf("empty keys: %+v", got)
	}

	if err := os.WriteFile(cfg, []byte(`{bad json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got = barkStatus(cfg, st); got["configured"] != false {
		t.Fatalf("invalid config should be unconfigured: %+v", got)
	}
}

func TestServiceUnitsIncludeBridgeAndBark(t *testing.T) {
	for _, want := range []string{"ufi-bridge", "ufi-bark"} {
		found := false
		for _, unit := range units {
			if unit == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing from units", want)
		}
		if !allowed(want, restartable) {
			t.Fatalf("%s should be restartable from the panel", want)
		}
	}
	if allowed("ufi-web", restartable) {
		t.Fatal("ufi-web should not be restartable from the panel")
	}
}
