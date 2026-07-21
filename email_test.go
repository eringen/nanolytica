package main

import (
	"sync"
	"testing"
	"time"
)

func TestEmailDispatchIsBounded(t *testing.T) {
	blocked := make(chan struct{})
	var done sync.WaitGroup
	defer close(blocked)
	for i := 0; i < cap(mailDispatchSlots); i++ {
		done.Add(1)
		if !queueEmail(func() error { defer done.Done(); <-blocked; return nil }) {
			t.Fatal("unexpected rejection")
		}
	}
	start := time.Now()
	if queueEmail(func() error { t.Error("overflow email was dispatched"); return nil }) {
		t.Fatal("accepted beyond capacity")
	}
	if time.Since(start) > time.Second {
		t.Fatal("dispatch blocked response")
	}
	// Release through a second channel to keep cleanup deterministic even on failure.
	t.Cleanup(func() { done.Wait() })
}
