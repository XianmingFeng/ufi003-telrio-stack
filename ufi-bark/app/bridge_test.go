package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBridgeClientReceivesIncomingSms(t *testing.T) {
	sock := filepath.Join("/tmp", fmt.Sprintf("ufi-bark-bridge-%d-%d.sock", os.Getpid(), time.Now().UnixNano()))
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	})
	request := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, _ := bufio.NewReader(conn).ReadString('\n')
		request <- line
		fmt.Fprintln(conn, `{"v":1,"type":"snapshot","connected":true,"replaced":false,"state":null}`)
		fmt.Fprintln(conn, `{"v":1,"type":"event","topic":"sms","seq":1,"data":{"type":"sms_appended","records":[{"seq":7,"device_id":"node-a","remote_id":"1700000000_1","direction":"in","peer_number":"+10000000001","text":"验证码 123456","timestamp_sec":1700000000,"otp_code":"123456"},{"seq":8,"device_id":"node-a","remote_id":"1700000001_2","direction":"out","peer_number":"+10000000002","text":"已发送","timestamp_sec":1700000001}]}}`)
		fmt.Fprintln(conn, `{"v":1,"type":"event","topic":"state","seq":2,"data":{"type":"device_updated"}}`)
		time.Sleep(100 * time.Millisecond)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan []SmsRecord, 4)
	go NewBridgeClient(sock, nil).Run(ctx, out)

	select {
	case line := <-request:
		if !strings.Contains(line, `"op":"subscribe"`) || !strings.Contains(line, `"sms"`) {
			t.Fatalf("unexpected subscribe request %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridge subscribe request timed out")
	}
	select {
	case records := <-out:
		if len(records) != 1 {
			t.Fatalf("expected one incoming record, got %+v", records)
		}
		rec := records[0]
		if rec.RemoteID != "1700000000_1" || rec.Direction != "in" || rec.Text != "验证码 123456" ||
			rec.PeerNumber != "+10000000001" || rec.TimestampSec != 1700000000 {
			t.Fatalf("unexpected record %+v", rec)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridge event timed out")
	}
	cancel()
}

func TestRunnerBridgeAndFileDedupe(t *testing.T) {
	cfg := testConfig(t)
	appendRecord(t, cfg.SMSFile, sms("700_1", "in", "+10000000001", "旧短信", 700))
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	live := sms("700_2", "in", "+10000000001", "实时短信", 701)
	res, err := r.StepBridge(ctx, []SmsRecord{live}, time.Unix(7010, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 1 {
		t.Fatalf("bridge push: res=%+v err=%v calls=%d", res, err, fake.count())
	}
	if fake.calls[0].Body != "实时短信" {
		t.Fatalf("unexpected body %+v", fake.calls)
	}

	appendRecord(t, cfg.SMSFile, live)
	res, err = r.Step(ctx, time.Unix(7011, 0))
	if err != nil || res.Queued != 0 || fake.count() != 1 {
		t.Fatalf("file duplicate: res=%+v err=%v calls=%d", res, err, fake.count())
	}
	res, err = r.StepBridge(ctx, []SmsRecord{live}, time.Unix(7012, 0))
	if err != nil || res.Queued != 0 || fake.count() != 1 {
		t.Fatalf("bridge duplicate: res=%+v err=%v calls=%d", res, err, fake.count())
	}

	missed := sms("700_3", "in", "+10000000001", "补漏短信", 702)
	appendRecord(t, cfg.SMSFile, missed)
	res, err = r.Step(ctx, time.Unix(7013, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 2 || fake.calls[1].Body != "补漏短信" {
		t.Fatalf("file fallback: res=%+v err=%v calls=%+v", res, err, fake.calls)
	}
	res, err = r.StepBridge(ctx, []SmsRecord{missed}, time.Unix(7014, 0))
	if err != nil || res.Queued != 0 || fake.count() != 2 {
		t.Fatalf("late bridge duplicate: res=%+v err=%v calls=%d", res, err, fake.count())
	}
}

func TestRunnerBridgeFirstEventBaselinesExistingFile(t *testing.T) {
	cfg := testConfig(t)
	appendRecord(t, cfg.SMSFile, sms("800_1", "in", "+10000000001", "历史短信", 800))
	fake := &fakePusher{}
	r, err := NewRunner(cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	live := sms("800_2", "in", "+10000000001", "新短信", 801)
	res, err := r.StepBridge(context.Background(), []SmsRecord{live}, time.Unix(8010, 0))
	if err != nil || res.Queued != 1 || res.Sent != 1 || fake.count() != 1 || fake.calls[0].Body != "新短信" {
		t.Fatalf("first bridge event: res=%+v err=%v calls=%+v", res, err, fake.calls)
	}
	if len(r.State().Seen) != 2 {
		t.Fatalf("baseline and live should both be seen: %v", r.State().Seen)
	}
}
