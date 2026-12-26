package logbuf

import (
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

// DefaultSampleCapacity is the default number of 1-second throughput samples retained.
const DefaultSampleCapacity = 60

// RecommendedSampleCapacity retains 15 minutes of 1-second samples for 1m/5m/15m chart windows.
const RecommendedSampleCapacity = 900

// ServerTraffic holds per-server throughput rates (bytes/sec) and active stream count.
type ServerTraffic struct {
	TxBps         float64 `json:"tx_bps"`
	RxBps         float64 `json:"rx_bps"`
	ActiveStreams int     `json:"active_streams,omitempty"`
}

// ServerCounters carries cumulative byte counters and active stream count for
// one server at a point in time, used by ThroughputHistory.RecordDetailed.
type ServerCounters struct {
	Name          string
	TxBytes       int64
	RxBytes       int64
	ActiveStreams int
}

// TrafficSample is a point-in-time TX/RX throughput measurement in bytes/sec,
// optionally carrying active stream count and per-server rate breakdowns.
type TrafficSample struct {
	Time          time.Time                `json:"time"`
	TxBps         float64                  `json:"tx_bps"`
	RxBps         float64                  `json:"rx_bps"`
	ActiveStreams int                      `json:"active_streams,omitempty"`
	Servers       map[string]ServerTraffic `json:"servers,omitempty"`
}

type prevServerBytes struct {
	tx int64
	rx int64
}

// ThroughputHistory computes and retains bounded TX/RX bytes/sec sparkline
// samples from monotonic cumulative byte counters, along with active stream
// counts and optional per-server rate series.
type ThroughputHistory struct {
	mu      sync.RWMutex
	samples []TrafficSample
	cap     int
	head    int
	count   int

	hasPrev     bool
	prevTime    time.Time
	prevTx      int64
	prevRx      int64
	prevServers map[string]prevServerBytes
}

// NewThroughputHistory creates a bounded ThroughputHistory (defaults to DefaultSampleCapacity if <= 0).
func NewThroughputHistory(capacity int) *ThroughputHistory {
	if capacity <= 0 {
		capacity = DefaultSampleCapacity
	}
	return &ThroughputHistory{
		samples: make([]TrafficSample, capacity),
		cap:     capacity,
	}
}

// Record ingests a cumulative (txBytes, rxBytes) observation at timestamp now,
// computes delta bytes/sec from the previous observation, appends it to the
// ring buffer, and returns the recorded sample.
//
// On the first observation after creation or Reset, a baseline zero-rate sample
// is recorded so sparkline renderers immediately have a starting anchor.
// If counters decrease (for example, across a session restart), deltas are clamped to 0.
func (h *ThroughputHistory) Record(now time.Time, txBytes, rxBytes int64) (TrafficSample, bool) {
	return h.RecordDetailed(now, txBytes, rxBytes, 0, nil)
}

// RecordDetailed ingests cumulative aggregate (txBytes, rxBytes), live active
// stream count, and optional per-server cumulative byte/stream counters.
func (h *ThroughputHistory) RecordDetailed(now time.Time, txBytes, rxBytes int64, activeStreams int, servers []ServerCounters) (TrafficSample, bool) {
	if now.IsZero() {
		now = time.Now()
	}
	if txBytes < 0 {
		txBytes = 0
	}
	if rxBytes < 0 {
		rxBytes = 0
	}
	if activeStreams < 0 {
		activeStreams = 0
	}
	sampleTime := now.UTC()

	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.hasPrev {
		h.hasPrev = true
		h.prevTime = now
		h.prevTx = txBytes
		h.prevRx = rxBytes
		var srvMap map[string]ServerTraffic
		if len(servers) > 0 {
			h.prevServers = make(map[string]prevServerBytes, len(servers))
			srvMap = make(map[string]ServerTraffic, len(servers))
			for _, sc := range servers {
				name := strings.TrimSpace(Sanitize(sc.Name))
				if name == "" {
					continue
				}
				tx := max(sc.TxBytes, int64(0))
				rx := max(sc.RxBytes, int64(0))
				streams := max(sc.ActiveStreams, 0)
				h.prevServers[name] = prevServerBytes{tx: tx, rx: rx}
				srvMap[name] = ServerTraffic{TxBps: 0, RxBps: 0, ActiveStreams: streams}
			}
			if len(srvMap) == 0 {
				srvMap = nil
			}
		}
		s := TrafficSample{
			Time:          sampleTime,
			TxBps:         0,
			RxBps:         0,
			ActiveStreams: activeStreams,
			Servers:       srvMap,
		}
		h.pushLocked(s)
		return cloneTrafficSample(s), true
	}

	dt := now.Sub(h.prevTime).Seconds()
	if dt < 0 {
		// Backward wall-clock jump (when caller passed a monotonic-stripped
		// timestamp): reset baseline so subsequent samples are not frozen.
		h.prevTime = now
		h.prevTx = txBytes
		h.prevRx = rxBytes
		if len(servers) > 0 {
			nextPrev := make(map[string]prevServerBytes, len(servers))
			for _, sc := range servers {
				name := strings.TrimSpace(Sanitize(sc.Name))
				if name == "" {
					continue
				}
				nextPrev[name] = prevServerBytes{
					tx: max(sc.TxBytes, int64(0)),
					rx: max(sc.RxBytes, int64(0)),
				}
			}
			h.prevServers = nextPrev
		} else {
			h.prevServers = nil
		}
		return TrafficSample{}, false
	}
	if dt == 0 {
		return TrafficSample{}, false
	}

	var dTx, dRx int64
	if txBytes >= h.prevTx {
		dTx = txBytes - h.prevTx
	}
	if rxBytes >= h.prevRx {
		dRx = rxBytes - h.prevRx
	}

	var srvMap map[string]ServerTraffic
	if len(servers) > 0 {
		srvMap = make(map[string]ServerTraffic, len(servers))
		nextPrev := make(map[string]prevServerBytes, len(servers))
		for _, sc := range servers {
			name := strings.TrimSpace(Sanitize(sc.Name))
			if name == "" {
				continue
			}
			tx := max(sc.TxBytes, int64(0))
			rx := max(sc.RxBytes, int64(0))
			streams := max(sc.ActiveStreams, 0)
			var sdTx, sdRx int64
			if prev, ok := h.prevServers[name]; ok {
				if tx >= prev.tx {
					sdTx = tx - prev.tx
				}
				if rx >= prev.rx {
					sdRx = rx - prev.rx
				}
			}
			nextPrev[name] = prevServerBytes{tx: tx, rx: rx}
			srvMap[name] = ServerTraffic{
				TxBps:         float64(sdTx) / dt,
				RxBps:         float64(sdRx) / dt,
				ActiveStreams: streams,
			}
		}
		h.prevServers = nextPrev
		if len(srvMap) == 0 {
			srvMap = nil
		}
	}

	h.prevTime = now
	h.prevTx = txBytes
	h.prevRx = rxBytes

	s := TrafficSample{
		Time:          sampleTime,
		TxBps:         float64(dTx) / dt,
		RxBps:         float64(dRx) / dt,
		ActiveStreams: activeStreams,
		Servers:       srvMap,
	}
	h.pushLocked(s)
	return cloneTrafficSample(s), true
}

// RecordSnapshot ingests aggregate payload counters, active stream count, and
// per-server transport/UDP counters directly from a core.Snapshot.
func (h *ThroughputHistory) RecordSnapshot(now time.Time, snap core.Snapshot) (TrafficSample, bool) {
	var servers []ServerCounters
	if len(snap.Servers) > 0 {
		servers = make([]ServerCounters, 0, len(snap.Servers))
		for _, srv := range snap.Servers {
			servers = append(servers, ServerCounters{
				Name:          srv.Name,
				TxBytes:       srv.TransportTxBytes + srv.DirectUDPTxBytes,
				RxBytes:       srv.TransportRxBytes + srv.DirectUDPRxBytes,
				ActiveStreams: srv.ActiveStreams,
			})
		}
	}
	return h.RecordDetailed(
		now,
		snap.Counters.PayloadTxBytes,
		snap.Counters.PayloadRxBytes,
		snap.Counters.ActiveStreams,
		servers,
	)
}

func (h *ThroughputHistory) pushLocked(s TrafficSample) {
	if h.count == h.cap {
		h.samples[h.head] = s
		h.head = (h.head + 1) % h.cap
		return
	}
	idx := (h.head + h.count) % h.cap
	h.samples[idx] = s
	h.count++
}

// Samples returns a chronological deep copy of all retained throughput samples.
func (h *ThroughputHistory) Samples() []TrafficSample {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.count == 0 {
		return []TrafficSample{}
	}
	out := make([]TrafficSample, h.count)
	for i := 0; i < h.count; i++ {
		out[i] = cloneTrafficSample(h.samples[(h.head+i)%h.cap])
	}
	return out
}

// SamplesForServer returns chronological samples projected onto one server
// (or aggregate samples when serverName is empty). Samples where serverName
// has no recorded stats yield zero rates/streams at that timestamp.
func (h *ThroughputHistory) SamplesForServer(serverName string) []TrafficSample {
	return h.SamplesWindow(0, serverName)
}

// SamplesWindow returns chronological samples within the trailing duration window
// (relative to the latest sample's timestamp; window <= 0 returns all retained
// samples), optionally projected onto serverName when non-empty.
func (h *ThroughputHistory) SamplesWindow(window time.Duration, serverName string) []TrafficSample {
	want := strings.TrimSpace(serverName)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.count == 0 {
		return []TrafficSample{}
	}
	var cutoff time.Time
	if window > 0 {
		latest := h.samples[(h.head+h.count-1)%h.cap].Time
		cutoff = latest.Add(-window)
	}
	out := make([]TrafficSample, 0, h.count)
	for i := 0; i < h.count; i++ {
		src := h.samples[(h.head+i)%h.cap]
		if !cutoff.IsZero() && src.Time.Before(cutoff) {
			continue
		}
		if want == "" {
			out = append(out, cloneTrafficSample(src))
			continue
		}
		proj := TrafficSample{Time: src.Time}
		if st, ok := lookupServerTraffic(src.Servers, want); ok {
			proj.TxBps = st.TxBps
			proj.RxBps = st.RxBps
			proj.ActiveStreams = st.ActiveStreams
		}
		out = append(out, proj)
	}
	return out
}

func lookupServerTraffic(m map[string]ServerTraffic, name string) (ServerTraffic, bool) {
	if len(m) == 0 {
		return ServerTraffic{}, false
	}
	if st, ok := m[name]; ok {
		return st, true
	}
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return ServerTraffic{}, false
}

// Latest returns the most recently recorded sample, or a zero TrafficSample if empty.
func (h *ThroughputHistory) Latest() TrafficSample {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.count == 0 {
		return TrafficSample{}
	}
	idx := (h.head + h.count - 1) % h.cap
	return cloneTrafficSample(h.samples[idx])
}

// Len returns the number of samples currently stored.
func (h *ThroughputHistory) Len() int {
	h.mu.RLock()
	n := h.count
	h.mu.RUnlock()
	return n
}

// Reset clears all stored samples and resets the monotonic counter baseline.
func (h *ThroughputHistory) Reset() {
	h.mu.Lock()
	for i := range h.samples {
		h.samples[i] = TrafficSample{}
	}
	h.head = 0
	h.count = 0
	h.hasPrev = false
	h.prevTime = time.Time{}
	h.prevTx = 0
	h.prevRx = 0
	h.prevServers = nil
	h.mu.Unlock()
}

func cloneTrafficSample(s TrafficSample) TrafficSample {
	if len(s.Servers) == 0 {
		s.Servers = nil
		return s
	}
	cp := make(map[string]ServerTraffic, len(s.Servers))
	for k, v := range s.Servers {
		cp[k] = v
	}
	s.Servers = cp
	return s
}
