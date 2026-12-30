package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

const (
	defaultServer       = "https://api.day.app"
	defaultGroup        = "短信"
	defaultTitle        = "新短信"
	defaultSMSFile      = "/srv/node-data/telrio/node/sms.jsonl"
	defaultStateFile    = "/var/lib/ufi-bark/state.json"
	defaultBridgeSocket = "/run/ufi-bridge/hub.sock"
)

type Config struct {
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

func DefaultConfig() Config {
	return Config{
		Server:        defaultServer,
		Group:         defaultGroup,
		Title:         defaultTitle,
		IncludeSender: true,
		SMSFile:       defaultSMSFile,
		StateFile:     defaultStateFile,
		BridgeSocket:  defaultBridgeSocket,
		DeviceID:      hostname(),
		PollMS:        1000,
		TimeoutSec:    10,
		RetryMaxSec:   60,
		MaxPending:    100,
		MaxSeen:       2000,
	}
}

func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) normalize() {
	c.Server = strings.TrimSpace(c.Server)
	c.DeviceKey = strings.TrimSpace(c.DeviceKey)
	c.Group = strings.TrimSpace(c.Group)
	c.Sound = strings.TrimSpace(c.Sound)
	c.Level = strings.TrimSpace(c.Level)
	c.Title = strings.TrimSpace(c.Title)
	c.SMSFile = strings.TrimSpace(c.SMSFile)
	c.StateFile = strings.TrimSpace(c.StateFile)
	c.BridgeSocket = strings.TrimSpace(c.BridgeSocket)
	c.DeviceID = strings.TrimSpace(c.DeviceID)
	if c.DeviceID == "" {
		c.DeviceID = hostname()
	}
	keys := make([]string, 0, len(c.DeviceKeys)+1)
	for _, k := range c.DeviceKeys {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 && c.DeviceKey != "" {
		keys = append(keys, c.DeviceKey)
	}
	c.DeviceKeys = keys
	if c.DeviceKey == "" && len(keys) > 0 {
		c.DeviceKey = keys[0]
	}
	if c.Server == "" {
		c.Server = defaultServer
	}
	if c.Group == "" {
		c.Group = defaultGroup
	}
	if c.Title == "" {
		c.Title = defaultTitle
	}
	if c.SMSFile == "" {
		c.SMSFile = defaultSMSFile
	}
	if c.StateFile == "" {
		c.StateFile = defaultStateFile
	}
	if c.PollMS < 100 {
		c.PollMS = 100
	}
	if c.TimeoutSec < 1 {
		c.TimeoutSec = 1
	}
	if c.RetryMaxSec < 1 {
		c.RetryMaxSec = 1
	}
	if c.MaxPending < 1 {
		c.MaxPending = 1
	}
	if c.MaxSeen < 1 {
		c.MaxSeen = 1
	}
}

func (c Config) keys() []string {
	keys := c.DeviceKeys
	if len(keys) == 0 && c.DeviceKey != "" {
		keys = []string{c.DeviceKey}
	}
	return keys
}

func (c Config) configured() bool { return len(c.keys()) > 0 }

func (c Config) endpoint() string {
	base := strings.TrimRight(c.Server, "/")
	if strings.HasSuffix(base, "/push") {
		return base
	}
	return base + "/push"
}

func (c Config) Validate() error {
	u, err := url.Parse(c.Server)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("server must be an http(s) URL with a host")
	}
	switch c.Level {
	case "", "active", "timeSensitive", "passive", "critical":
	default:
		return fmt.Errorf("invalid level %q", c.Level)
	}
	if c.SMSFile == "" || c.StateFile == "" {
		return errors.New("sms_file and state_file are required")
	}
	return nil
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(h)
}
