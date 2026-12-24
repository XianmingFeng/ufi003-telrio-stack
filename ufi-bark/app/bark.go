package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type pushRequest struct {
	DeviceKey  string   `json:"device_key,omitempty"`
	DeviceKeys []string `json:"device_keys,omitempty"`
	Title      string   `json:"title,omitempty"`
	Subtitle   string   `json:"subtitle,omitempty"`
	Body       string   `json:"body"`
	Group      string   `json:"group,omitempty"`
	Sound      string   `json:"sound,omitempty"`
	Level      string   `json:"level,omitempty"`
	IsArchive  int      `json:"isArchive,omitempty"`
}

type barkResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Pusher sends one notification. BarkClient is the production implementation;
// tests can substitute a fake.
type Pusher interface {
	Push(ctx context.Context, title, subtitle, body string) error
}

type BarkClient struct {
	endpoint string
	keys     []string
	group    string
	sound    string
	level    string
	http     *http.Client
}

func NewBarkClient(cfg Config) *BarkClient {
	return &BarkClient{
		endpoint: cfg.endpoint(),
		keys:     append([]string(nil), cfg.keys()...),
		group:    cfg.Group,
		sound:    cfg.Sound,
		level:    cfg.Level,
		http:     &http.Client{Timeout: time.Duration(cfg.TimeoutSec) * time.Second},
	}
}

func (b *BarkClient) Push(ctx context.Context, title, subtitle, body string) error {
	if len(b.keys) == 0 {
		return errors.New("bark device key not configured")
	}
	msg := pushRequest{
		Title:     title,
		Subtitle:  subtitle,
		Body:      body,
		Group:     b.group,
		Sound:     b.sound,
		Level:     b.level,
		IsArchive: 1,
	}
	if len(b.keys) == 1 {
		msg.DeviceKey = b.keys[0]
	} else {
		msg.DeviceKeys = b.keys
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("bark http %d: %s", resp.StatusCode, responseSnippet(respBody))
	}
	if len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}
	var br barkResponse
	if err := json.Unmarshal(respBody, &br); err != nil {
		return fmt.Errorf("bark response: %w", err)
	}
	if br.Code != 200 {
		return fmt.Errorf("bark code %d: %s", br.Code, strings.TrimSpace(br.Message))
	}
	return nil
}

func responseSnippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func makeNotification(rec SmsRecord, cfg Config) (title, subtitle, body string) {
	title = cfg.Title
	if title == "" {
		title = defaultTitle
	}
	peer := strings.TrimSpace(rec.PeerNumber)
	if cfg.IncludeSender && peer != "" {
		title += " · " + peer
	}
	if cfg.IncludeLine {
		line := strings.TrimSpace(rec.LineLabel)
		if line == "" {
			line = strings.TrimSpace(rec.LineNumber)
		}
		subtitle = line
	}
	body = rec.Text
	if strings.TrimSpace(body) == "" {
		body = "（空短信）"
	}
	return title, subtitle, body
}
