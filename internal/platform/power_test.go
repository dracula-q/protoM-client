package platform

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDetectClockSleepJump(t *testing.T) {
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	interval := 5 * time.Second
	threshold := 15 * time.Second

	// Normal tick: no wake.
	if detectClockSleepJump(base, 0, base.Add(5*time.Second), 5*time.Second, interval, threshold) {
		t.Fatal("normal 5s tick should not trigger wake")
	}
	// Small NTP forward slew (+3s): no wake.
	if detectClockSleepJump(base, 0, base.Add(8*time.Second), 5*time.Second, interval, threshold) {
		t.Fatal("small 3s NTP slew should not trigger wake")
	}
	// Backward NTP jump (-60s): no wake.
	if detectClockSleepJump(base, 0, base.Add(-55*time.Second), 5*time.Second, interval, threshold) {
		t.Fatal("backward clock step should not trigger wake")
	}
	// Monotonic clock paused during 60s suspend: wake!
	if !detectClockSleepJump(base, 0, base.Add(65*time.Second), 5*time.Second, interval, threshold) {
		t.Fatal("60s wall jump with paused monotonic clock must trigger wake")
	}
	// Both clocks jumped 45s (ticker frozen during suspend): wake!
	if !detectClockSleepJump(base, 0, base.Add(45*time.Second), 45*time.Second, interval, threshold) {
		t.Fatal("45s jump beyond interval+threshold must trigger wake")
	}
}

func TestWatchSleepResume_DeterministicClockAndDebounce(t *testing.T) {
	var (
		mu      sync.Mutex
		curWall = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
		curMono = time.Duration(0)
	)
	tickCh := make(chan time.Time, 8)
	platformWakeCh := make(chan struct{}, 4)

	var wakeCount atomic.Int32
	wakeSignal := make(chan struct{}, 8)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchSleepResumeWith(ctx, func() {
			wakeCount.Add(1)
			wakeSignal <- struct{}{}
		}, sleepWatchConfig{
			interval:  5 * time.Second,
			threshold: 15 * time.Second,
			debounce:  3 * time.Second,
			sample: func() (time.Time, time.Duration) {
				mu.Lock()
				defer mu.Unlock()
				return curWall, curMono
			},
			newTicker: func(time.Duration) (<-chan time.Time, func()) {
				return tickCh, func() {}
			},
			platform: func(pctx context.Context, onWake func()) {
				for {
					select {
					case <-pctx.Done():
						return
					case <-platformWakeCh:
						onWake()
					}
				}
			},
		})
	}()

	// 1. Normal tick -> no wake.
	mu.Lock()
	curWall = curWall.Add(5 * time.Second)
	curMono += 5 * time.Second
	mu.Unlock()
	tickCh <- time.Now()
	time.Sleep(20 * time.Millisecond)
	if wakeCount.Load() != 0 {
		t.Fatalf("unexpected wake on normal tick: %d", wakeCount.Load())
	}

	// 2. Simulate 90s sleep (wall jumps +95s, mono only +5s) -> wake #1.
	mu.Lock()
	curWall = curWall.Add(95 * time.Second)
	curMono += 5 * time.Second
	mu.Unlock()
	tickCh <- time.Now()
	select {
	case <-wakeSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for clock-jump wake")
	}

	// 3. Immediate platform D-Bus wake within 3s debounce window -> coalesced (still 1).
	platformWakeCh <- struct{}{}
	time.Sleep(30 * time.Millisecond)
	if wakeCount.Load() != 1 {
		t.Fatalf("expected debounced wakeCount=1, got %d", wakeCount.Load())
	}

	// 4. Advance monotonic past debounce window, then trigger platform wake -> wake #2.
	mu.Lock()
	curWall = curWall.Add(10 * time.Second)
	curMono += 10 * time.Second
	mu.Unlock()
	platformWakeCh <- struct{}{}
	select {
	case <-wakeSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for platform wake")
	}
	if wakeCount.Load() != 2 {
		t.Fatalf("expected wakeCount=2, got %d", wakeCount.Load())
	}

	// 5. Clean cancellation exits promptly.
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchSleepResume did not exit cleanly on context cancellation")
	}
}
