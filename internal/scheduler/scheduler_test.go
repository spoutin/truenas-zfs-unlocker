package scheduler_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ablack/truenas-zfs-unlocker/internal/scheduler"
)

func TestParseScheduleFormats(t *testing.T) {
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		expr     string
		wantNext time.Time
	}{
		{
			name:     "7-field supercronic every 10 seconds with unlock command",
			expr:     "*/10 * * * * * * unlock",
			wantNext: base.Add(10 * time.Second),
		},
		{
			name:     "7-field supercronic every 10 minutes with unlock command",
			expr:     "0 */10 * * * * * unlock",
			wantNext: base.Add(10 * time.Minute),
		},
		{
			name:     "6-field with seconds and unlock command",
			expr:     "*/15 * * * * * unlock",
			wantNext: base.Add(15 * time.Second),
		},
		{
			name:     "5-field standard cron without command",
			expr:     "*/10 * * * *",
			wantNext: base.Add(10 * time.Minute),
		},
		{
			name:     "5-field standard cron with unlock command",
			expr:     "*/10 * * * * unlock",
			wantNext: base.Add(10 * time.Minute),
		},
		{
			name:     "descriptor @every 5m",
			expr:     "@every 5m",
			wantNext: base.Add(5 * time.Minute),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sched, err := scheduler.Parse(tc.expr)
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.expr, err)
			}
			got := sched.Next(base)
			if !got.Equal(tc.wantNext) {
				t.Errorf("Next(%v) = %v, want %v", base, got, tc.wantNext)
			}
		})
	}
}

func TestParseScheduleInvalid(t *testing.T) {
	invalids := []string{
		"",
		"not a cron",
		"* * *",
		"0 */10 * * * * 2025 unlock", // non-wildcard year unsupported
	}
	for _, expr := range invalids {
		if _, err := scheduler.Parse(expr); err == nil {
			t.Errorf("Parse(%q) expected error, got nil", expr)
		}
	}
}

func TestRunExecutesAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var count atomic.Int32
	done := make(chan error, 1)

	go func() {
		done <- scheduler.Run(ctx, "@every 1s", time.UTC, func(runCtx context.Context) {
			if count.Add(1) >= 1 {
				cancel()
			}
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not execute and stop within 3s")
	}

	if count.Load() < 1 {
		t.Errorf("job count = %d, want >= 1", count.Load())
	}
}
