package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheStaleWhileRevalidate(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	c := &Cache{}
	v, fresh := c.get(1, func() M { calls.Add(1); <-release; return M{"n": 1} })
	if v != nil || fresh {
		t.Fatalf("first get: v=%v fresh=%v", v, fresh)
	}
	for deadline := time.Now().Add(time.Second); calls.Load() != 1 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("load not started: calls=%d", calls.Load())
	}
	v, fresh = c.get(1, func() M { calls.Add(1); return nil })
	if v != nil || fresh || calls.Load() != 1 {
		t.Fatal("concurrent get started a second load")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	v, fresh = c.get(1, func() M { calls.Add(1); return nil })
	if !fresh || v == nil || v["n"] != 1 {
		t.Fatalf("expected fresh cached value: v=%v fresh=%v", v, fresh)
	}
	time.Sleep(1100 * time.Millisecond)
	v, fresh = c.get(1, func() M { calls.Add(1); return M{"n": 2} })
	if fresh || v == nil || v["n"] != 1 {
		t.Fatalf("expected stale value during refresh: v=%v fresh=%v", v, fresh)
	}
	time.Sleep(20 * time.Millisecond)
	v, fresh = c.get(1, func() M { calls.Add(1); return nil })
	if !fresh || v["n"] != 2 {
		t.Fatalf("expected refreshed value: v=%v fresh=%v", v, fresh)
	}
	c.clear()
	v, fresh = c.get(1, func() M { return M{"n": 3} })
	if fresh {
		t.Fatal("cleared cache should not be fresh on next get")
	}
	time.Sleep(20 * time.Millisecond)
	v, fresh = c.get(1, func() M { return nil })
	if !fresh || v["n"] != 3 {
		t.Fatalf("expected refreshed value after clear: v=%v fresh=%v", v, fresh)
	}
}

func TestCacheClearDiscardsInflightLoad(t *testing.T) {
	release := make(chan struct{})
	c := &Cache{}
	if _, fresh := c.get(10, func() M { <-release; return M{"old": true} }); fresh {
		t.Fatal("first get should be stale")
	}
	c.clear()
	close(release)
	time.Sleep(20 * time.Millisecond)
	if _, fresh := c.get(10, func() M { return M{"new": true} }); fresh {
		t.Fatal("cleared cache should reload")
	}
	time.Sleep(20 * time.Millisecond)
	v, fresh := c.get(10, func() M { return nil })
	if !fresh || v["new"] != true || v["old"] != nil {
		t.Fatalf("stale in-flight value was committed: v=%v fresh=%v", v, fresh)
	}
}
