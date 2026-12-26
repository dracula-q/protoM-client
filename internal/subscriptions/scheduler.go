package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

const (
	// MinIntervalHours is the minimum allowed auto-update interval (1 hour).
	MinIntervalHours = 1
	// DefaultIntervalHours is the default auto-update interval when unset (24 hours).
	DefaultIntervalHours = 24
	// DefaultSchedulerTick is how often the background scheduler checks for due subscriptions.
	DefaultSchedulerTick = 1 * time.Minute
)

var (
	// ErrSubscriptionNotFound is returned by TriggerNow when no subscription matches subID.
	ErrSubscriptionNotFound = errors.New("subscriptions: subscription not found")
	// ErrSchedulerClosed is returned when TriggerNow is called after Close.
	ErrSchedulerClosed = errors.New("subscriptions: scheduler is closed")
	// ErrSyncInProgress is returned when a sync for the same subscription ID is already running.
	ErrSyncInProgress = errors.New("subscriptions: sync already in progress")
)

// maxIntervalHours is the largest whole-hour duration representable by
// time.Duration without overflowing into a negative value.
const maxIntervalHours int64 = (1<<63 - 1) / int64(time.Hour)

// EffectiveInterval converts an IntervalHours setting into a duration,
// defaulting <= 0 to 24h, clamping to at least 1h, and saturating at the
// maximum representable duration so an oversized remote header or persisted
// value cannot overflow into a negative interval and force every tick to sync.
func EffectiveInterval(hours int) time.Duration {
	if hours <= 0 {
		return time.Duration(DefaultIntervalHours) * time.Hour
	}
	if hours < MinIntervalHours {
		hours = MinIntervalHours
	}
	if int64(hours) > maxIntervalHours {
		return time.Duration(maxIntervalHours) * time.Hour
	}
	return time.Duration(hours) * time.Hour
}

// SchedulerOptions configures a background subscription Scheduler.
type SchedulerOptions struct {
	Settings     *settings.Store
	Profiles     *profiles.Store
	Fetcher      *Fetcher
	TickInterval time.Duration
	Now          func() time.Time
	OnSync       func(subID string, res SyncResult, updated settings.SubscriptionMeta, err error)
}

// Scheduler periodically synchronizes subscriptions that have AutoUpdate enabled
// and supports on-demand refreshes via TriggerNow.
type Scheduler struct {
	settingsStore *settings.Store
	profileStore  *profiles.Store
	fetcher       *Fetcher
	tickInterval  time.Duration
	nowFn         func() time.Time
	onSync        func(subID string, res SyncResult, updated settings.SubscriptionMeta, err error)

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once

	mu         sync.Mutex
	closed     bool
	nextGen    uint64
	invalidGen map[string]uint64
	inFlight   map[string]context.CancelFunc
	subLocks   map[string]*sync.Mutex
}

// NewScheduler creates and starts a background subscription Scheduler.
// Call Close to stop background activity and wait for in-flight syncs.
func NewScheduler(opts SchedulerOptions) (*Scheduler, error) {
	if opts.Settings == nil {
		return nil, errors.New("subscriptions: settings store is required")
	}
	if opts.Profiles == nil {
		return nil, errors.New("subscriptions: profiles store is required")
	}
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = NewFetcher(nil)
	}
	tick := opts.TickInterval
	if tick <= 0 {
		tick = DefaultSchedulerTick
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Scheduler{
		settingsStore: opts.Settings,
		profileStore:  opts.Profiles,
		fetcher:       fetcher,
		tickInterval:  tick,
		nowFn:         nowFn,
		onSync:        opts.OnSync,
		ctx:           ctx,
		cancel:        cancel,
		invalidGen:    make(map[string]uint64),
		inFlight:      make(map[string]context.CancelFunc),
		subLocks:      make(map[string]*sync.Mutex),
	}

	s.wg.Add(1)
	go s.loop()
	return s, nil
}

// TriggerNow immediately synchronizes the subscription identified by subID and
// persists its updated metadata into settings.Store.
// If subID is empty, all configured subscriptions are synchronized sequentially.
func (s *Scheduler) TriggerNow(ctx context.Context, subID string) (SyncResult, settings.SubscriptionMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return SyncResult{}, settings.SubscriptionMeta{}, ErrSchedulerClosed
	}
	s.mu.Unlock()

	subID = strings.TrimSpace(subID)
	snap := s.settingsStore.Get()

	if subID == "" {
		var combined SyncResult
		var lastSub settings.SubscriptionMeta
		var firstErr error
		for _, sub := range snap.Subscriptions {
			if ctx.Err() != nil {
				return combined, lastSub, ctx.Err()
			}
			res, updated, err := s.syncOne(ctx, sub)
			combined.Added += res.Added
			combined.Updated += res.Updated
			combined.Changed += res.Changed
			combined.Unchanged += res.Unchanged
			combined.Removed += res.Removed
			combined.Total += res.Total
			combined.ProfileIDs = append(combined.ProfileIDs, res.ProfileIDs...)
			combined.ServerIDs = append(combined.ServerIDs, res.ServerIDs...)
			combined.AddedNames = append(combined.AddedNames, res.AddedNames...)
			combined.UpdatedNames = append(combined.UpdatedNames, res.UpdatedNames...)
			combined.RemovedNames = append(combined.RemovedNames, res.RemovedNames...)
			lastSub = updated
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return combined, lastSub, firstErr
	}

	for _, sub := range snap.Subscriptions {
		if sub.ID == subID {
			return s.syncOne(ctx, sub)
		}
	}
	return SyncResult{}, settings.SubscriptionMeta{}, fmt.Errorf("%w: %q", ErrSubscriptionNotFound, subID)
}

// Close cancels the scheduler background loop and any in-flight syncs, then
// waits for all active sync operations to finish cleanly.
func (s *Scheduler) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		cancels := make([]context.CancelFunc, 0, len(s.inFlight))
		for _, fn := range s.inFlight {
			cancels = append(cancels, fn)
		}
		s.mu.Unlock()
		s.cancel()
		for _, fn := range cancels {
			fn()
		}
		s.wg.Wait()
	})
	return nil
}

func (s *Scheduler) loop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()

	// Run one initial due check immediately so overdue subscriptions don't wait a full tick.
	s.checkDue()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.checkDue()
		}
	}
}

func (s *Scheduler) checkDue() {
	now := s.nowFn()
	subs := s.settingsStore.Get().Subscriptions
	for _, sub := range subs {
		if s.ctx.Err() != nil {
			return
		}
		if !sub.AutoUpdate || strings.TrimSpace(sub.ID) == "" || strings.TrimSpace(sub.URL) == "" {
			continue
		}
		interval := EffectiveInterval(sub.IntervalHours)
		if !sub.LastUpdated.IsZero() && now.Sub(sub.LastUpdated) < interval {
			continue
		}
		_, _, _ = s.syncOne(s.ctx, sub)
	}
}

func (s *Scheduler) subMutex(subID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.subLocks[subID]
	if !ok {
		m = &sync.Mutex{}
		s.subLocks[subID] = m
	}
	return m
}

// WithSubscriptionLock cancels any in-flight sync for subID (when invalidateInFlight
// is true), invalidates older in-flight results, and executes fn while holding the
// per-subscription commit lock so concurrent syncs cannot recreate deleted profiles.
func (s *Scheduler) WithSubscriptionLock(subID string, invalidateInFlight bool, fn func() error) error {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return ErrSubscriptionNotFound
	}
	var cancel context.CancelFunc
	if invalidateInFlight {
		s.mu.Lock()
		s.nextGen++
		s.invalidGen[subID] = s.nextGen
		cancel = s.inFlight[subID]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	subMu := s.subMutex(subID)
	subMu.Lock()
	defer subMu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// RemoveSubscription atomically invalidates any in-flight sync for subID,
// removes subID from settings.Store, and optionally deletes all profiles owned
// by subID while holding the per-subscription lock.
func (s *Scheduler) RemoveSubscription(subID string, deleteProfiles bool, onProfileDeleted func(profileID string)) error {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return ErrSubscriptionNotFound
	}
	return s.WithSubscriptionLock(subID, true, func() error {
		found := false
		_, err := s.settingsStore.Update(func(cfg *settings.Settings) error {
			next := make([]settings.SubscriptionMeta, 0, len(cfg.Subscriptions))
			for _, sub := range cfg.Subscriptions {
				if sub.ID == subID {
					found = true
					continue
				}
				next = append(next, sub)
			}
			if !found {
				return fmt.Errorf("%w: %q", ErrSubscriptionNotFound, subID)
			}
			cfg.Subscriptions = next
			return nil
		})
		if err != nil {
			return err
		}
		if !deleteProfiles || s.profileStore == nil {
			return nil
		}
		var delErrs []error
		for _, m := range s.profileStore.List() {
			if m.SubscriptionID != subID {
				continue
			}
			if derr := s.profileStore.Delete(m.ID); derr != nil && !errors.Is(derr, profiles.ErrProfileNotFound) {
				delErrs = append(delErrs, fmt.Errorf("subscriptions: delete profile %s: %w", m.ID, derr))
				continue
			}
			if onProfileDeleted != nil {
				onProfileDeleted(m.ID)
			}
		}
		return errors.Join(delErrs...)
	})
}

func (s *Scheduler) syncOne(ctx context.Context, sub settings.SubscriptionMeta) (SyncResult, settings.SubscriptionMeta, error) {
	fetchCtx, gen, ok, busyErr := s.tryBegin(ctx, sub.ID)
	if !ok {
		return SyncResult{}, sub, busyErr
	}
	defer s.end(sub.ID)

	parsed, err := FetchAndParseSubscription(fetchCtx, sub, s.fetcher)

	subMu := s.subMutex(sub.ID)
	subMu.Lock()

	// Verify subscription was neither invalidated nor removed before touching profiles/settings.
	if s.isInvalidated(sub.ID, gen) || !s.subscriptionExists(sub.ID) {
		subMu.Unlock()
		return SyncResult{}, sub, fmt.Errorf("%w: %q", ErrSubscriptionNotFound, sub.ID)
	}

	var (
		res     SyncResult
		updated = sub
	)
	if err != nil {
		updated.LastError = profiles.RedactError(err)
	} else {
		res, updated, err = ApplyParsedSubscription(s.profileStore, sub, parsed)
		if err == nil && !s.nowFn().IsZero() {
			updated.LastUpdated = s.nowFn().UTC()
		}
	}

	// Persist updated subscription metadata back into settings.Store if still
	// present, performing a selective field-level merge so concurrent user
	// edits (Name, IntervalHours, URL, AutoUpdate) are never overwritten.
	stillPresent := false
	_, persistErr := s.settingsStore.Update(func(cfg *settings.Settings) error {
		for i := range cfg.Subscriptions {
			if cfg.Subscriptions[i].ID == sub.ID {
				stillPresent = true
				cur := &cfg.Subscriptions[i]
				MergeSyncMeta(cur, updated, parsed, err)
				updated = *cur
				break
			}
		}
		return nil
	})
	subMu.Unlock()

	if err == nil && persistErr != nil {
		err = persistErr
	}
	if err == nil && !stillPresent {
		err = fmt.Errorf("%w: %q", ErrSubscriptionNotFound, sub.ID)
	}

	if s.onSync != nil {
		s.onSync(sub.ID, res, updated, err)
	}
	return res, updated, err
}

func (s *Scheduler) isInvalidated(subID string, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalidGen[subID] >= gen
}

func (s *Scheduler) subscriptionExists(subID string) bool {
	cfg := s.settingsStore.Get()
	if !s.settingsStore.MemoryOnly() {
		if reloaded, err := s.settingsStore.Reload(); err == nil {
			cfg = reloaded
		}
	}
	for _, item := range cfg.Subscriptions {
		if item.ID == subID {
			return true
		}
	}
	return false
}

func (s *Scheduler) tryBegin(ctx context.Context, subID string) (context.Context, uint64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, 0, false, ErrSchedulerClosed
	}
	if _, exists := s.inFlight[subID]; exists {
		return nil, 0, false, ErrSyncInProgress
	}
	s.wg.Add(1)
	s.nextGen++
	gen := s.nextGen
	fetchCtx, fetchCancel := context.WithCancel(ctx)
	s.inFlight[subID] = fetchCancel
	return fetchCtx, gen, true, nil
}

func (s *Scheduler) end(subID string) {
	s.mu.Lock()
	cancel := s.inFlight[subID]
	delete(s.inFlight, subID)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Done()
}
