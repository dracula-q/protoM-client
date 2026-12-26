package platform

import (
	"context"
	"sync"
	"time"
)

const (
	defaultSleepPollInterval  = 5 * time.Second
	defaultSleepJumpThreshold = 15 * time.Second
	defaultSleepDebounce      = 3 * time.Second
)

type sleepWatchConfig struct {
	interval  time.Duration
	threshold time.Duration
	debounce  time.Duration
	sample    func() (wall time.Time, mono time.Duration)
	newTicker func(d time.Duration) (ch <-chan time.Time, stop func())
	platform  func(ctx context.Context, onWake func())
}

// WatchSleepResume blocks until ctx is cancelled, invoking onResume whenever
// the host wakes from sleep/suspend.
//
// It combines a portable wall-clock vs monotonic-clock jump detector with
// OS-native suspend/resume notifications (systemd-logind D-Bus PrepareForSleep
// on Linux; WM_POWERBROADCAST on Windows) and coalesces duplicate wake signals.
func WatchSleepResume(ctx context.Context, onResume func()) {
	if ctx == nil || onResume == nil {
		return
	}
	start := time.Now()
	watchSleepResumeWith(ctx, onResume, sleepWatchConfig{
		interval:  defaultSleepPollInterval,
		threshold: defaultSleepJumpThreshold,
		debounce:  defaultSleepDebounce,
		sample: func() (time.Time, time.Duration) {
			return time.Now().Round(0), time.Since(start)
		},
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		platform: watchPlatformSleepResume,
	})
}

func watchSleepResumeWith(ctx context.Context, onResume func(), cfg sleepWatchConfig) {
	if cfg.interval <= 0 {
		cfg.interval = defaultSleepPollInterval
	}
	if cfg.threshold <= 0 {
		cfg.threshold = defaultSleepJumpThreshold
	}
	if cfg.debounce < 0 {
		cfg.debounce = 0
	}

	var (
		mu        sync.Mutex
		hasFired  bool
		lastFired time.Duration
	)
	trigger := func() {
		if ctx.Err() != nil {
			return
		}
		_, mono := cfg.sample()
		mu.Lock()
		if hasFired && cfg.debounce > 0 && mono-lastFired < cfg.debounce {
			mu.Unlock()
			return
		}
		hasFired = true
		lastFired = mono
		mu.Unlock()
		onResume()
	}

	var wg sync.WaitGroup
	if cfg.platform != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg.platform(ctx, trigger)
		}()
	}

	tickCh, stopTicker := cfg.newTicker(cfg.interval)
	defer func() {
		stopTicker()
		wg.Wait()
	}()

	prevWall, prevMono := cfg.sample()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-tickCh:
			if !ok {
				return
			}
			curWall, curMono := cfg.sample()
			if detectClockSleepJump(prevWall, prevMono, curWall, curMono, cfg.interval, cfg.threshold) {
				trigger()
			}
			prevWall, prevMono = curWall, curMono
		}
	}
}

// detectClockSleepJump returns true if the wall clock advanced significantly
// beyond the monotonic clock (monotonic paused during suspend) or jumped ahead
// far beyond the expected polling interval. Backward NTP steps return false.
func detectClockSleepJump(prevWall time.Time, prevMono time.Duration, curWall time.Time, curMono time.Duration, interval, threshold time.Duration) bool {
	wallDelta := curWall.Sub(prevWall)
	monoDelta := curMono - prevMono
	if wallDelta <= 0 {
		return false
	}
	// Case 1: Monotonic clock paused while host slept (Linux CLOCK_MONOTONIC,
	// Windows QPC/tick count): wallDelta >> monoDelta.
	if wallDelta-monoDelta >= threshold {
		return true
	}
	// Case 2: Monotonic clock kept running or ticker was frozen across suspend:
	// wallDelta >> interval + threshold.
	if wallDelta >= interval+threshold {
		return true
	}
	return false
}
