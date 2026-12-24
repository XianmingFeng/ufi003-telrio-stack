package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func logf(format string, args ...any) {
	log.Printf(format, args...)
}

func main() {
	configPath := flag.String("config", "/etc/ufi-bark/config.json", "path to JSON config")
	testPush := flag.Bool("test", false, "send a test Bark push using the config and exit")
	flag.Parse()

	if *testPush {
		cfg, err := LoadConfig(*configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "config error: %v\n", err)
			os.Exit(1)
		}
		if !cfg.configured() {
			fmt.Fprintln(os.Stderr, "bark device_key is empty; edit config first")
			os.Exit(1)
		}
		client := NewBarkClient(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.TimeoutSec)*time.Second)
		defer cancel()
		if err := client.Push(ctx, "ufi-bark 测试", "", "Bark 推送通道正常"); err != nil {
			fmt.Fprintf(os.Stderr, "test push failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("test push sent")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	for {
		cfg, err := LoadConfig(*configPath)
		if err != nil {
			logf("config error: %v; retrying in 5s", err)
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if !cfg.configured() {
			logf("bark device_key is empty; waiting for %s", *configPath)
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}
		pusher := NewBarkClient(cfg)
		runner, err := NewRunner(cfg, pusher)
		if err != nil {
			logf("state error: %v; retrying in 5s", err)
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}
		var incoming chan []SmsRecord
		if cfg.BridgeSocket != "" {
			incoming = make(chan []SmsRecord, 16)
			client := NewBridgeClient(cfg.BridgeSocket, logf)
			go client.Run(ctx, incoming)
		}
		logf("started: sms_file=%s state_file=%s poll_ms=%d bridge=%s", cfg.SMSFile, cfg.StateFile, cfg.PollMS, cfg.BridgeSocket)
		runner.Run(ctx, incoming)
		return
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
