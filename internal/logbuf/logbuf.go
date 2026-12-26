// Package logbuf provides a thread-safe, secret-redacting log ring buffer,
// live throughput sparkline sampler, and redacted diagnostic bundle exporter
// shared across protoM desktop and mobile clients.
package logbuf

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

// Level classifies log entries in the client log viewer.
type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// DefaultCapacity is the default maximum number of log entries retained in a Ring.
const DefaultCapacity = 500

// Entry is a single secret-redacted client log record.
type Entry struct {
	Seq       uint64    `json:"seq"`
	Time      time.Time `json:"time"`
	Level     Level     `json:"level"`
	Component string    `json:"component"`
	Message   string    `json:"message"`
}

var (
	reSubPathToken = regexp.MustCompile(`(?i)(/sub(?:scription)?s?/)(\[REDACTED(?:_[A-Z]+)?\]|[^/\s?#"'<>)\]}]+)`)
	reQuerySecret  = regexp.MustCompile(`(?i)([?&](?:token|key|secret|password|passwd|auth|access_token|sub_token)=)("\[REDACTED(?:_[A-Z]+)?\]"|\[REDACTED(?:_[A-Z]+)?\]|[^&\s"'<>)\]}]+)`)
)

// Sanitize scrubs protoM links, hex keys/IDs, credentials, auth headers,
// subscription URL tokens, and secret query parameters from text.
func Sanitize(s string) string {
	if s == "" {
		return ""
	}
	out := profiles.SanitizeText(s)
	out = reSubPathToken.ReplaceAllString(out, "${1}[REDACTED]")
	out = reQuerySecret.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

// NormalizeLevel coerces arbitrary level strings to one of the known Level
// constants, defaulting to LevelInfo for empty or unknown values.
func NormalizeLevel(level Level) Level {
	switch strings.ToLower(strings.TrimSpace(string(level))) {
	case string(LevelDebug), "dbg":
		return LevelDebug
	case string(LevelWarn), "warning":
		return LevelWarn
	case string(LevelError), "err":
		return LevelError
	default:
		return LevelInfo
	}
}

// Ring is a thread-safe bounded circular buffer of redacted log entries.
type Ring struct {
	mu       sync.RWMutex
	entries  []Entry
	cap      int
	head     int
	count    int
	nextSeq  uint64
	nowFn    func() time.Time
	onChange func()
	subs     map[uint64]chan Entry
	nextSub  uint64
}

// NewRing creates a bounded Ring with the given capacity (defaults to DefaultCapacity if <= 0).
func NewRing(capacity int) *Ring {
	return NewRingWithClock(capacity, nil)
}

// NewRingWithClock creates a Ring with a custom clock function (primarily for tests).
func NewRingWithClock(capacity int, nowFn func() time.Time) *Ring {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Ring{
		entries: make([]Entry, capacity),
		cap:     capacity,
		nowFn:   nowFn,
		subs:    make(map[uint64]chan Entry),
	}
}

// SetOnChange registers an optional callback invoked asynchronously-safe
// (outside the lock) whenever entries are added or cleared.
func (r *Ring) SetOnChange(fn func()) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

// Subscribe returns a buffered channel receiving newly added entries and a
// cancel function. Slow subscribers drop entries rather than blocking writers.
func (r *Ring) Subscribe() (<-chan Entry, func()) {
	ch := make(chan Entry, 64)
	r.mu.Lock()
	r.nextSub++
	id := r.nextSub
	r.subs[id] = ch
	r.mu.Unlock()

	cancel := func() {
		r.mu.Lock()
		if sub, ok := r.subs[id]; ok {
			delete(r.subs, id)
			close(sub)
		}
		r.mu.Unlock()
	}
	return ch, cancel
}

// Add appends a redacted log entry to the ring buffer and notifies listeners.
func (r *Ring) Add(level Level, component, msg string) Entry {
	cleanComponent := strings.TrimSpace(Sanitize(component))
	if cleanComponent == "" {
		cleanComponent = "client"
	}
	cleanMsg := strings.TrimSpace(Sanitize(msg))

	r.mu.Lock()
	r.nextSeq++
	entry := Entry{
		Seq:       r.nextSeq,
		Time:      r.nowFn().UTC(),
		Level:     NormalizeLevel(level),
		Component: cleanComponent,
		Message:   cleanMsg,
	}
	idx := (r.head + r.count) % r.cap
	if r.count == r.cap {
		r.entries[r.head] = entry
		r.head = (r.head + 1) % r.cap
	} else {
		r.entries[idx] = entry
		r.count++
	}
	for _, ch := range r.subs {
		select {
		case ch <- entry:
		default:
		}
	}
	cb := r.onChange
	r.mu.Unlock()

	if cb != nil {
		cb()
	}
	return entry
}

// Addf formats and appends a redacted log entry.
func (r *Ring) Addf(level Level, component, format string, args ...any) Entry {
	return r.Add(level, component, fmt.Sprintf(format, args...))
}

// AddError appends a redacted error entry using profiles.RedactError.
func (r *Ring) AddError(component, prefix string, err error) Entry {
	if err == nil {
		return r.Add(LevelError, component, prefix)
	}
	redacted := Sanitize(profiles.RedactError(err))
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return r.Add(LevelError, component, redacted)
	}
	return r.Add(LevelError, component, prefix+": "+redacted)
}

// List returns matching entries in chronological order (ascending Seq).
// levelFilter matches "" or "all" (all levels), or "debug", "info", "warn", "error" (case-insensitive).
// query performs a case-insensitive substring match over Component, Message, and Level.
func (r *Ring) List(levelFilter, query string) []Entry {
	lvl := strings.ToLower(strings.TrimSpace(levelFilter))
	if lvl == "all" {
		lvl = ""
	}
	if lvl == "dbg" {
		lvl = string(LevelDebug)
	}
	if lvl == "warning" {
		lvl = string(LevelWarn)
	}
	if lvl == "err" {
		lvl = string(LevelError)
	}
	if lvl == "" {
		return r.ListLevels(nil, query)
	}
	return r.ListLevels([]Level{Level(lvl)}, query)
}

// ListLevels returns matching entries in chronological order (ascending Seq)
// filtered by any of the supplied levels (empty slice matches all levels) and
// a case-insensitive substring query over Component, Message, and Level.
func (r *Ring) ListLevels(levels []Level, query string) []Entry {
	var allowed map[string]struct{}
	if len(levels) > 0 {
		allowed = make(map[string]struct{}, len(levels))
		for _, lv := range levels {
			s := strings.ToLower(strings.TrimSpace(string(lv)))
			if s == "" || s == "all" {
				allowed = nil
				break
			}
			switch s {
			case "dbg":
				s = string(LevelDebug)
			case "warning":
				s = string(LevelWarn)
			case "err":
				s = string(LevelError)
			}
			allowed[s] = struct{}{}
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))

	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.count == 0 {
		return []Entry{}
	}
	out := make([]Entry, 0, r.count)
	for i := 0; i < r.count; i++ {
		e := r.entries[(r.head+i)%r.cap]
		if allowed != nil {
			if _, ok := allowed[string(e.Level)]; !ok {
				continue
			}
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(e.Component), q) &&
				!strings.Contains(strings.ToLower(e.Message), q) &&
				!strings.Contains(strings.ToLower(string(e.Level)), q) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// Len returns the number of entries currently stored in the ring.
func (r *Ring) Len() int {
	r.mu.RLock()
	n := r.count
	r.mu.RUnlock()
	return n
}

// Clear removes all entries from the ring buffer while preserving monotonic sequence numbers.
func (r *Ring) Clear() {
	r.mu.Lock()
	for i := range r.entries {
		r.entries[i] = Entry{}
	}
	r.head = 0
	r.count = 0
	cb := r.onChange
	r.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// FormatText renders entries as compact, redacted monospace lines.
func FormatText(entries []Entry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	for i, e := range entries {
		ts := ""
		if !e.Time.IsZero() {
			ts = e.Time.UTC().Format("15:04:05")
		}
		lvl := strings.ToUpper(string(NormalizeLevel(e.Level)))
		fmt.Fprintf(&b, "%s [%-5s] %s: %s", ts, lvl, Sanitize(e.Component), Sanitize(e.Message))
		if i < len(entries)-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}
