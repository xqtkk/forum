package ratelimit

import (
	"sync"
	"testing"
	"time"
)

func TestBucketBurstThenRefill(t *testing.T) {
	b := NewBucket(500*time.Millisecond, 3)
	start := time.Unix(1000, 0)
	for i := 0; i < 3; i++ {
		if !b.AllowAt(start) {
			t.Fatalf("burst request %d refused", i)
		}
	}
	if b.AllowAt(start) {
		t.Fatal("request over the burst allowed")
	}
	if b.AllowAt(start.Add(400 * time.Millisecond)) {
		t.Fatal("token refilled too early")
	}
	if !b.AllowAt(start.Add(500 * time.Millisecond)) {
		t.Fatal("token not refilled after one interval")
	}
	// A long pause refills only up to the burst size.
	later := start.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if !b.AllowAt(later) {
			t.Fatalf("refilled request %d refused", i)
		}
	}
	if b.AllowAt(later) {
		t.Fatal("bucket grew past its burst")
	}
	// A clock going backwards gives no extra tokens.
	if b.AllowAt(later.Add(-time.Minute)) {
		t.Fatal("clock skew produced a token")
	}
}

func TestBucketConcurrent(t *testing.T) {
	b := NewBucket(time.Hour, 50)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b.Allow() {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 50 {
		t.Fatalf("allowed %d requests, want 50", allowed)
	}
}
