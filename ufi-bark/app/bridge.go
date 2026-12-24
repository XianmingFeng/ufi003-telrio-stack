package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"
)

const (
	bridgeRetryInitial = 2 * time.Second
	bridgeRetryMax     = 30 * time.Second
	bridgeMaxLine      = 1 << 20
)

type bridgeMessage struct {
	V     int             `json:"v"`
	Type  string          `json:"type"`
	Topic string          `json:"topic"`
	Data  json.RawMessage `json:"data"`
}

type smsAppended struct {
	Type    string      `json:"type"`
	Records []SmsRecord `json:"records"`
}

type BridgeClient struct {
	socket string
	logf   func(string, ...any)
}

func NewBridgeClient(socket string, logf func(string, ...any)) *BridgeClient {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &BridgeClient{socket: socket, logf: logf}
}

// Run subscribes to the bridge's sms topic and forwards incoming SMS batches
// until ctx is cancelled. The periodic file scan in Runner remains the
// fallback for gaps while the bridge is unavailable.
func (b *BridgeClient) Run(ctx context.Context, out chan<- []SmsRecord) {
	backoff := bridgeRetryInitial
	for {
		if ctx.Err() != nil {
			return
		}
		got, err := b.session(ctx, out)
		if ctx.Err() != nil {
			return
		}
		if got {
			backoff = bridgeRetryInitial
		}
		b.logf("bridge %s disconnected: %v; retrying in %s", b.socket, err, backoff)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff *= 2
		if backoff > bridgeRetryMax {
			backoff = bridgeRetryMax
		}
	}
}

func (b *BridgeClient) session(ctx context.Context, out chan<- []SmsRecord) (bool, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", b.socket)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if _, err := conn.Write([]byte(`{"v":1,"op":"subscribe","topics":["sms"]}` + "\n")); err != nil {
		return false, err
	}
	b.logf("bridge subscribed: %s", b.socket)
	got := false
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), bridgeMaxLine)
	for scanner.Scan() {
		got = true
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg bridgeMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if msg.Type != "event" || msg.Topic != "sms" {
			continue
		}
		records := bridgeRecords(msg.Data)
		if len(records) == 0 {
			continue
		}
		select {
		case out <- records:
		case <-ctx.Done():
			return got, ctx.Err()
		}
	}
	if err := scanner.Err(); err != nil {
		return got, err
	}
	return got, errors.New("eof")
}

func bridgeRecords(data json.RawMessage) []SmsRecord {
	var event smsAppended
	if err := json.Unmarshal(data, &event); err != nil || event.Type != "sms_appended" {
		return nil
	}
	records := make([]SmsRecord, 0, len(event.Records))
	for _, rec := range event.Records {
		if rec.Direction == "in" {
			records = append(records, rec)
		}
	}
	return records
}
