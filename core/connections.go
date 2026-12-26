package core

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

// DefaultClosedConnectionsCap is the default number of recently closed
// connections retained in a ConnectionTracker ring buffer.
const DefaultClosedConnectionsCap = 500

// ConnectionRecord describes one active or recently closed proxied/tunneled
// connection observed by Engine. All string fields are sanitized so secret
// credentials or protoM links never appear in UI tables or diagnostic exports.
type ConnectionRecord struct {
	ID          uint64    `json:"id"`
	Network     string    `json:"network"`             // "tcp" or "udp"
	Destination string    `json:"destination"`         // domain if known, else IP
	DestIP      string    `json:"dest_ip,omitempty"`   // resolved or literal destination IP
	DestPort    uint16    `json:"dest_port"`           // destination port
	Outbound    string    `json:"outbound"`            // server name, "direct", or "block"
	Rule        string    `json:"rule,omitempty"`      // matched rule or rule-set label
	Reason      string    `json:"reason,omitempty"`    // e.g. "profile default", "rule:direct", "rule:server", "rule:block", "pin", "bypass"
	App         string    `json:"app,omitempty"`       // empty unless reliably attributed
	StartedAt   time.Time `json:"started_at"`          // connection start timestamp (UTC)
	ClosedAt    time.Time `json:"closed_at,omitempty"` // zero while Active is true
	TxBytes     int64     `json:"tx_bytes"`            // client -> destination payload bytes
	RxBytes     int64     `json:"rx_bytes"`            // destination -> client payload bytes
	Active      bool      `json:"active"`
}

// ConnectionsSnapshot summarizes active and retained closed connections.
type ConnectionsSnapshot struct {
	ActiveCount int                `json:"active_count"`
	ClosedCount int                `json:"closed_count"`
	Connections []ConnectionRecord `json:"connections"`
}

type activeConnEntry struct {
	mu      sync.RWMutex
	rec     ConnectionRecord
	txBytes atomic.Int64
	rxBytes atomic.Int64
}

func (e *activeConnEntry) snapshot() ConnectionRecord {
	e.mu.RLock()
	rec := e.rec
	e.mu.RUnlock()
	rec.TxBytes = e.txBytes.Load()
	rec.RxBytes = e.rxBytes.Load()
	return rec
}

// ConnectionHandle tracks one live connection registered in a ConnectionTracker.
// All methods are nil-safe and safe for concurrent use from multiple goroutines.
type ConnectionHandle struct {
	tracker   *ConnectionTracker
	entry     *activeConnEntry
	closeOnce sync.Once
}

// ID returns the connection's monotonic identifier (0 for a nil handle).
func (h *ConnectionHandle) ID() uint64 {
	if h == nil || h.entry == nil {
		return 0
	}
	return h.entry.rec.ID
}

// AddBytes records client->remote (tx) and remote->client (rx) payload byte deltas.
func (h *ConnectionHandle) AddBytes(tx, rx int64) {
	if h == nil || h.entry == nil {
		return
	}
	if tx > 0 {
		h.entry.txBytes.Add(tx)
	}
	if rx > 0 {
		h.entry.rxBytes.Add(rx)
	}
}

// UpdateDestination updates the connection's displayed destination and/or resolved IP
// (for example once SNI or DNS attribution learns a domain name).
func (h *ConnectionHandle) UpdateDestination(destination, destIP string) {
	if h == nil || h.entry == nil {
		return
	}
	destination = sanitizeConnField(destination)
	destIP = sanitizeConnField(destIP)
	h.entry.mu.Lock()
	if destination != "" {
		h.entry.rec.Destination = destination
	}
	if destIP != "" {
		h.entry.rec.DestIP = destIP
	}
	h.entry.mu.Unlock()
}

// SetOutbound updates or clears the resolved outbound server/action for the connection.
// An empty string indicates the outbound server is not yet confirmed (rendered as "—" in UI).
func (h *ConnectionHandle) SetOutbound(outbound string) {
	if h == nil || h.entry == nil {
		return
	}
	outbound = sanitizeConnField(outbound)
	h.entry.mu.Lock()
	h.entry.rec.Outbound = outbound
	h.entry.mu.Unlock()
}

// UpdateRoute updates the resolved outbound, rule label, and reason for the connection.
func (h *ConnectionHandle) UpdateRoute(outbound, rule, reason string) {
	if h == nil || h.entry == nil {
		return
	}
	outbound = sanitizeConnField(outbound)
	rule = sanitizeConnField(rule)
	reason = sanitizeConnField(reason)
	h.entry.mu.Lock()
	if outbound != "" {
		h.entry.rec.Outbound = outbound
	}
	if rule != "" {
		h.entry.rec.Rule = rule
	}
	if reason != "" {
		h.entry.rec.Reason = reason
	}
	h.entry.mu.Unlock()
}

// Close marks the connection as closed and moves its final record into the
// tracker's bounded closed-connections ring buffer. Close is idempotent.
func (h *ConnectionHandle) Close() {
	if h == nil || h.tracker == nil || h.entry == nil {
		return
	}
	h.closeOnce.Do(func() {
		h.tracker.closeEntry(h.entry)
	})
}

// ConnectionTracker is a bounded, thread-safe registry of all active connections
// plus a circular buffer of recently closed connections.
type ConnectionTracker struct {
	mu          sync.RWMutex
	nextID      uint64
	active      map[uint64]*activeConnEntry
	closed      []ConnectionRecord
	closedCap   int
	closedHead  int
	closedCount int
	nowFn       func() time.Time
}

// NewConnectionTracker creates a ConnectionTracker retaining up to closedCap
// recently closed connections (defaults to DefaultClosedConnectionsCap if <= 0).
func NewConnectionTracker(closedCap int) *ConnectionTracker {
	return newConnectionTrackerWithClock(closedCap, nil)
}

func newConnectionTrackerWithClock(closedCap int, nowFn func() time.Time) *ConnectionTracker {
	if closedCap <= 0 {
		closedCap = DefaultClosedConnectionsCap
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &ConnectionTracker{
		active:    make(map[uint64]*activeConnEntry),
		closed:    make([]ConnectionRecord, closedCap),
		closedCap: closedCap,
		nowFn:     nowFn,
	}
}

// Open registers a new active connection and returns its lifecycle handle.
func (t *ConnectionTracker) Open(rec ConnectionRecord) *ConnectionHandle {
	if t == nil {
		return nil
	}
	now := t.nowFn().UTC()
	clean := sanitizeConnectionRecord(rec)
	if clean.StartedAt.IsZero() {
		clean.StartedAt = now
	} else {
		clean.StartedAt = clean.StartedAt.UTC()
	}
	clean.ClosedAt = time.Time{}
	clean.Active = true

	entry := &activeConnEntry{rec: clean}
	if clean.TxBytes > 0 {
		entry.txBytes.Store(clean.TxBytes)
	}
	if clean.RxBytes > 0 {
		entry.rxBytes.Store(clean.RxBytes)
	}

	t.mu.Lock()
	t.nextID++
	entry.rec.ID = t.nextID
	if t.active == nil {
		t.active = make(map[uint64]*activeConnEntry)
	}
	t.active[entry.rec.ID] = entry
	t.mu.Unlock()

	return &ConnectionHandle{
		tracker: t,
		entry:   entry,
	}
}

// RecordBlocked appends an immediately closed blocked connection record to the
// retained closed history so UI tables can display rule-blocked attempts.
func (t *ConnectionTracker) RecordBlocked(rec ConnectionRecord) ConnectionRecord {
	if t == nil {
		return ConnectionRecord{}
	}
	now := t.nowFn().UTC()
	if strings.TrimSpace(rec.Outbound) == "" {
		rec.Outbound = string(RouteActionBlock)
	}
	if strings.TrimSpace(rec.Reason) == "" {
		rec.Reason = "rule:block"
	}
	clean := sanitizeConnectionRecord(rec)
	if clean.StartedAt.IsZero() {
		clean.StartedAt = now
	} else {
		clean.StartedAt = clean.StartedAt.UTC()
	}
	clean.ClosedAt = now
	clean.Active = false

	t.mu.Lock()
	t.nextID++
	clean.ID = t.nextID
	t.pushClosedLocked(clean)
	t.mu.Unlock()
	return clean
}

func (t *ConnectionTracker) closeEntry(entry *activeConnEntry) {
	now := t.nowFn().UTC()
	rec := entry.snapshot()
	rec.Active = false
	rec.ClosedAt = now

	t.mu.Lock()
	if _, ok := t.active[rec.ID]; ok {
		delete(t.active, rec.ID)
		t.pushClosedLocked(rec)
	}
	t.mu.Unlock()
}

func (t *ConnectionTracker) pushClosedLocked(rec ConnectionRecord) {
	if t.closedCap <= 0 {
		return
	}
	if t.closedCount == t.closedCap {
		t.closed[t.closedHead] = rec
		t.closedHead = (t.closedHead + 1) % t.closedCap
		return
	}
	idx := (t.closedHead + t.closedCount) % t.closedCap
	t.closed[idx] = rec
	t.closedCount++
}

// ActiveCount returns the number of currently active tracked connections.
func (t *ConnectionTracker) ActiveCount() int {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	n := len(t.active)
	t.mu.RUnlock()
	return n
}

// Snapshot returns all active connections (newest first by ID) followed by
// recently closed connections (newest first).
func (t *ConnectionTracker) Snapshot() []ConnectionRecord {
	return t.SnapshotWithStats().Connections
}

// SnapshotWithStats returns active/closed counts and the ordered connection slice.
func (t *ConnectionTracker) SnapshotWithStats() ConnectionsSnapshot {
	if t == nil {
		return ConnectionsSnapshot{Connections: []ConnectionRecord{}}
	}
	t.mu.RLock()
	activeEntries := make([]*activeConnEntry, 0, len(t.active))
	for _, e := range t.active {
		activeEntries = append(activeEntries, e)
	}
	closedCount := t.closedCount
	closedCopy := make([]ConnectionRecord, closedCount)
	// Read closed ring in reverse chronological order (most recently closed first).
	for i := 0; i < closedCount; i++ {
		idx := (t.closedHead + closedCount - 1 - i) % t.closedCap
		closedCopy[i] = t.closed[idx]
	}
	t.mu.RUnlock()

	activeRecs := make([]ConnectionRecord, len(activeEntries))
	for i, e := range activeEntries {
		activeRecs[i] = e.snapshot()
	}
	sort.Slice(activeRecs, func(i, j int) bool {
		return activeRecs[i].ID > activeRecs[j].ID
	})

	out := make([]ConnectionRecord, 0, len(activeRecs)+len(closedCopy))
	out = append(out, activeRecs...)
	out = append(out, closedCopy...)

	return ConnectionsSnapshot{
		ActiveCount: len(activeRecs),
		ClosedCount: closedCount,
		Connections: out,
	}
}

// ClearClosed removes all retained closed connections while preserving active ones.
func (t *ConnectionTracker) ClearClosed() {
	if t == nil {
		return
	}
	t.mu.Lock()
	for i := range t.closed {
		t.closed[i] = ConnectionRecord{}
	}
	t.closedHead = 0
	t.closedCount = 0
	t.mu.Unlock()
}

// CloseAllActive transitions any still-open connections to closed (used during
// session teardown so disconnected sessions never leave stuck Active rows).
func (t *ConnectionTracker) CloseAllActive() {
	if t == nil {
		return
	}
	now := t.nowFn().UTC()
	t.mu.Lock()
	if len(t.active) == 0 {
		t.mu.Unlock()
		return
	}
	entries := make([]*activeConnEntry, 0, len(t.active))
	for _, e := range t.active {
		entries = append(entries, e)
	}
	clear(t.active)
	t.mu.Unlock()

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].rec.ID < entries[j].rec.ID
	})

	t.mu.Lock()
	for _, e := range entries {
		rec := e.snapshot()
		rec.Active = false
		rec.ClosedAt = now
		t.pushClosedLocked(rec)
	}
	t.mu.Unlock()
}

func sanitizeConnectionRecord(rec ConnectionRecord) ConnectionRecord {
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "tcp" && netName != "udp" {
		if netName == "" {
			netName = "tcp"
		} else {
			netName = sanitizeConnField(netName)
		}
	}
	rec.Network = netName
	rec.Destination = sanitizeConnField(rec.Destination)
	rec.DestIP = sanitizeConnField(rec.DestIP)
	if rec.Destination == "" && rec.DestIP != "" {
		rec.Destination = rec.DestIP
	}
	rec.Outbound = sanitizeConnField(rec.Outbound)
	rec.Rule = sanitizeConnField(rec.Rule)
	rec.Reason = sanitizeConnField(rec.Reason)
	rec.App = sanitizeConnField(rec.App)
	if rec.TxBytes < 0 {
		rec.TxBytes = 0
	}
	if rec.RxBytes < 0 {
		rec.RxBytes = 0
	}
	return rec
}

func sanitizeConnField(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.TrimSpace(profiles.SanitizeText(s))
}
