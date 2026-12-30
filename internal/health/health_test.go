package health

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestReportNamesTheFailedCheck(t *testing.T) {
	c := NewChecker(map[string]Check{
		"good": func(context.Context) error { return nil },
		"bad":  func(context.Context) error { return errors.New("secret host refused") },
	}, time.Second, time.Minute, zap.NewNop())

	r := c.Report()
	if r.Healthy() || r.Checks["good"] != StatusOK || r.Checks["bad"] != StatusUnavailable {
		t.Fatalf("report = %+v", r)
	}
}

func TestReportGivesUpOnACheckThatIgnoresItsContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c := NewChecker(map[string]Check{
		"stuck": func(context.Context) error { <-release; return nil },
	}, 20*time.Millisecond, time.Minute, zap.NewNop())

	got := make(chan Report, 1)
	go func() { got <- c.Report() }()
	select {
	case r := <-got:
		if r.Healthy() {
			t.Fatal("a check that never answered was reported healthy")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Report waited past the timeout")
	}
}

func TestReportSharesOneRoundUntilItExpires(t *testing.T) {
	const ttl = 200 * time.Millisecond
	var runs atomic.Int32
	c := NewChecker(map[string]Check{
		"counted": func(context.Context) error {
			if runs.Add(1) == 1 {
				return errors.New("down")
			}
			return nil
		},
	}, time.Second, ttl, zap.NewNop())

	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { c.Report() })
	}
	wg.Wait()
	if n := runs.Load(); n != 1 {
		t.Fatalf("50 callers caused %d rounds, want 1", n)
	}

	time.Sleep(ttl + 50*time.Millisecond)
	if !c.Report().Healthy() {
		t.Fatal("the failure outlived its ttl")
	}
}
