package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type SmsRecord struct {
	DeviceID     string `json:"device_id"`
	RemoteID     string `json:"remote_id"`
	LineICCID    string `json:"line_iccid"`
	LineNumber   string `json:"line_number"`
	LineLabel    string `json:"line_label"`
	Direction    string `json:"direction"`
	PeerNumber   string `json:"peer_number"`
	Text         string `json:"text"`
	TimestampSec int64  `json:"timestamp_sec"`
}

type PendingPush struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle,omitempty"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
	Attempts  int    `json:"attempts"`
	NextTry   int64  `json:"next_try"`
}

type State struct {
	Inode   uint64        `json:"inode"`
	Offset  int64         `json:"offset"`
	Seen    []string      `json:"seen"`
	Pending []PendingPush `json:"pending"`
}

type StepResult struct {
	Queued     int
	Sent       int
	Failed     int
	PushFailed bool
}

type Runner struct {
	cfg         Config
	pusher      Pusher
	state       State
	seen        map[string]struct{}
	initialized bool
	dirty       bool
}

func loadState(path string) (State, bool, error) {
	var st State
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, false, fmt.Errorf("parse state: %w", err)
	}
	return st, true, nil
}

func saveState(path string, st State) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.CreateTemp(dir, ".state-*")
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
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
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

func NewRunner(cfg Config, pusher Pusher) (*Runner, error) {
	st, exists, err := loadState(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	r := &Runner{
		cfg:         cfg,
		pusher:      pusher,
		state:       st,
		seen:        make(map[string]struct{}, len(st.Seen)),
		initialized: exists,
	}
	for _, k := range st.Seen {
		r.seen[k] = struct{}{}
	}
	return r, nil
}

func (r *Runner) State() State { return r.state }

func (r *Runner) Save() error {
	if !r.dirty {
		return nil
	}
	if err := saveState(r.cfg.StateFile, r.state); err != nil {
		return err
	}
	r.dirty = false
	return nil
}

func inodeOf(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func recordKey(rec SmsRecord) string {
	if id := strings.TrimSpace(rec.RemoteID); id != "" {
		return "id:" + id
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s", rec.TimestampSec, rec.Direction, rec.PeerNumber, rec.Text)))
	return "h:" + hex.EncodeToString(sum[:8])
}

func (r *Runner) markSeen(key string) bool {
	if _, ok := r.seen[key]; ok {
		return false
	}
	r.seen[key] = struct{}{}
	r.state.Seen = append(r.state.Seen, key)
	if len(r.state.Seen) > r.cfg.MaxSeen {
		drop := len(r.state.Seen) - r.cfg.MaxSeen
		for _, k := range r.state.Seen[:drop] {
			delete(r.seen, k)
		}
		r.state.Seen = append([]string(nil), r.state.Seen[drop:]...)
	}
	r.dirty = true
	return true
}

// parseLines feeds complete newline-terminated lines from data into fn and
// returns the number of bytes consumed.
func parseLines(data []byte, fn func(SmsRecord)) int {
	consumed := 0
	pos := 0
	for {
		idx := bytes.IndexByte(data[pos:], '\n')
		if idx < 0 {
			break
		}
		line := bytes.TrimSpace(data[pos : pos+idx])
		pos += idx + 1
		consumed = pos
		if len(line) == 0 {
			continue
		}
		var rec SmsRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		fn(rec)
	}
	return consumed
}

func (r *Runner) Poll(now int64) ([]SmsRecord, error) {
	f, err := os.Open(r.cfg.SMSFile)
	if errors.Is(err, os.ErrNotExist) {
		if !r.initialized {
			// No history file yet: start at the beginning so the first SMS
			// that creates the file is pushed.
			r.initialized = true
			r.state.Inode = 0
			r.state.Offset = 0
			r.dirty = true
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	if !r.initialized {
		// First run with an existing history file: record everything as
		// baseline without pushing old messages.
		data, err := io.ReadAll(io.LimitReader(f, 8<<20))
		if err != nil {
			return nil, err
		}
		r.state.Inode = inodeOf(info)
		r.state.Offset = int64(parseLines(data, func(rec SmsRecord) { r.markSeen(recordKey(rec)) }))
		r.initialized = true
		r.dirty = true
		return nil, nil
	}

	inode := inodeOf(info)
	if inode != r.state.Inode || info.Size() < r.state.Offset {
		r.state.Inode = inode
		r.state.Offset = 0
		r.dirty = true
	}
	if r.state.Offset < 0 {
		r.state.Offset = 0
	}
	if _, err := f.Seek(r.state.Offset, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil {
		return nil, err
	}
	var fresh []SmsRecord
	consumed := parseLines(data, func(rec SmsRecord) {
		if !r.markSeen(recordKey(rec)) {
			return
		}
		if rec.Direction == "in" {
			fresh = append(fresh, rec)
		}
	})
	if consumed > 0 {
		r.state.Offset += int64(consumed)
		r.dirty = true
	}
	return fresh, nil
}

func (r *Runner) enqueue(records []SmsRecord, now int64) int {
	queued := 0
	for _, rec := range records {
		title, subtitle, body := makeNotification(rec, r.cfg)
		p := PendingPush{
			ID:        recordKey(rec),
			Title:     title,
			Subtitle:  subtitle,
			Body:      body,
			CreatedAt: now,
		}
		r.state.Pending = append(r.state.Pending, p)
		queued++
		r.dirty = true
	}
	if len(r.state.Pending) > r.cfg.MaxPending {
		drop := len(r.state.Pending) - r.cfg.MaxPending
		r.state.Pending = append([]PendingPush(nil), r.state.Pending[drop:]...)
		r.dirty = true
	}
	return queued
}

func backoff(attempts, maxSec int) int64 {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 6 {
		shift = 6
	}
	delay := int64(2 << shift)
	if int64(maxSec) > 0 && delay > int64(maxSec) {
		delay = int64(maxSec)
	}
	return delay
}

func (r *Runner) SendPending(ctx context.Context, now int64) (sent, failed int) {
	if len(r.state.Pending) == 0 {
		return 0, 0
	}
	remaining := make([]PendingPush, 0, len(r.state.Pending))
	for _, p := range r.state.Pending {
		if p.NextTry > now {
			remaining = append(remaining, p)
			continue
		}
		err := r.pusher.Push(ctx, p.Title, p.Subtitle, p.Body)
		r.dirty = true
		if err == nil {
			sent++
			continue
		}
		failed++
		p.Attempts++
		p.NextTry = now + backoff(p.Attempts, r.cfg.RetryMaxSec)
		remaining = append(remaining, p)
	}
	r.state.Pending = remaining
	return sent, failed
}

// Step scans the SMS log, queues incoming messages, saves state and retries
// due pushes. It returns counts only; callers must not log message bodies.
func (r *Runner) Step(ctx context.Context, now time.Time) (StepResult, error) {
	nowSec := now.Unix()
	fresh, err := r.Poll(nowSec)
	if err != nil {
		return StepResult{}, err
	}
	res := StepResult{Queued: r.enqueue(fresh, nowSec)}
	if err := r.Save(); err != nil {
		return res, err
	}
	res.Sent, res.Failed = r.SendPending(ctx, nowSec)
	res.PushFailed = res.Failed > 0
	if err := r.Save(); err != nil {
		return res, err
	}
	return res, nil
}

// HandleBridge queues incoming SMS records delivered by ufi-bridge using the
// same persisted seen set as the file scan. The first event on a fresh state
// establishes the file baseline before accepting live records.
func (r *Runner) HandleBridge(records []SmsRecord, now int64) (int, error) {
	if !r.initialized {
		if _, err := r.Poll(now); err != nil {
			return 0, err
		}
	}
	fresh := make([]SmsRecord, 0, len(records))
	for _, rec := range records {
		if r.cfg.DeviceID != "" && rec.DeviceID != "" && rec.DeviceID != r.cfg.DeviceID {
			continue
		}
		if !r.markSeen(recordKey(rec)) {
			continue
		}
		if rec.Direction == "in" {
			fresh = append(fresh, rec)
		}
	}
	return r.enqueue(fresh, now), nil
}

// StepBridge handles one bridge event batch and then retries due pushes.
func (r *Runner) StepBridge(ctx context.Context, records []SmsRecord, now time.Time) (StepResult, error) {
	nowSec := now.Unix()
	queued, err := r.HandleBridge(records, nowSec)
	if err != nil {
		return StepResult{}, err
	}
	res := StepResult{Queued: queued}
	if err := r.Save(); err != nil {
		return res, err
	}
	res.Sent, res.Failed = r.SendPending(ctx, nowSec)
	res.PushFailed = res.Failed > 0
	if err := r.Save(); err != nil {
		return res, err
	}
	return res, nil
}

func (r *Runner) logResult(res StepResult, err error) {
	if err != nil {
		logf("step: %v", err)
		return
	}
	if res.Queued > 0 || res.Sent > 0 || res.Failed > 0 {
		logf("sms queued=%d sent=%d failed=%d pending=%d", res.Queued, res.Sent, res.Failed, len(r.state.Pending))
	}
}

func (r *Runner) Run(ctx context.Context, incoming <-chan []SmsRecord) {
	interval := time.Duration(r.cfg.PollMS) * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = r.Save()
			return
		case now := <-ticker.C:
			res, err := r.Step(ctx, now)
			r.logResult(res, err)
		case records, ok := <-incoming:
			if !ok {
				incoming = nil
				continue
			}
			res, err := r.StepBridge(ctx, records, time.Now())
			r.logResult(res, err)
		}
	}
}
