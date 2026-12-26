package balance

import (
	"context"
	"sync"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

type ctxFake struct {
	*fake
	canceled chan struct{}
	once     sync.Once
}

func (c *ctxFake) OpenContext(ctx context.Context, a mux.Addr, first []byte) (*mux.Stream, error) {
	c.mu.Lock()
	hold := c.hold
	c.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			c.once.Do(func() { close(c.canceled) })
			return nil, ctx.Err()
		}
	}
	return c.Open(a, first)
}

// Regression: when hedging selects a faster server, the losing slow server's
// OpenContext must be canceled promptly.
func TestHedgingCancelsLosingBackend(t *testing.T) {
	bs, fs := fakes(2)
	cf := &ctxFake{fake: fs[0], canceled: make(chan struct{})}
	fs[0].hold = make(chan struct{})
	bs[0] = cf

	b := mustNew(t, bs, Options{Mode: ModeSingle, HedgeDelay: 20 * time.Millisecond})
	if _, err := b.Open(host(1), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cf.canceled:
	case <-time.After(time.Second):
		t.Fatal("losing hedged backend was not canceled")
	}
}

// Regression: in single mode with failover off, if server 0 is down but server 1
// is pinned, DialUDP must still succeed and route pinned datagrams to server 1.
func TestDialUDPFallsBackToPinnedWhenDefaultDown(t *testing.T) {
	bs, fs := fakes(2)
	fs[0].down = true
	b := mustNew(t, bs, Options{
		Mode:       ModeSingle,
		NoFailover: true,
		Pins:       map[string]int{"game.example": 1},
	})
	d, err := b.DialUDP(func(mux.Addr, []byte) {})
	if err != nil {
		t.Fatalf("DialUDP failed even though pinned server is up: %v", err)
	}
	defer d.Close()
	game := mux.Addr{ATYP: 3, Host: "game.example", Port: 3478}
	if err := d.Send(game, []byte("ok")); err != nil {
		t.Fatalf("Send to pinned server: %v", err)
	}
	if len(fs[1].sent()) != 1 {
		t.Fatalf("expected 1 datagram on pinned server, got %d", len(fs[1].sent()))
	}
}

type orderedDatagrams struct {
	mu      sync.Mutex
	order   []byte
	lost    chan struct{}
	sendGap time.Duration
}

func (o *orderedDatagrams) Lost() <-chan struct{} { return o.lost }
func (o *orderedDatagrams) Close() error          { return nil }
func (o *orderedDatagrams) Send(_ mux.Addr, payload []byte) error {
	if o.sendGap > 0 {
		time.Sleep(o.sendGap)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(payload) > 0 {
		o.order = append(o.order, payload[0])
	}
	return nil
}

type delayedUDPBackend struct {
	*fake
	gate chan struct{}
	od   *orderedDatagrams
}

func (d *delayedUDPBackend) DialUDP(_ func(mux.Addr, []byte), _ bool) (Datagrams, error) {
	<-d.gate
	return d.od, nil
}

// Regression: datagrams queued while opening an association must be flushed in
// order before subsequent Send() calls overtake them.
func TestQueuedDatagramsPreserveOrder(t *testing.T) {
	bs, fs := fakes(2)
	od := &orderedDatagrams{lost: make(chan struct{}), sendGap: 2 * time.Millisecond}
	gate := make(chan struct{})
	bs[1] = &delayedUDPBackend{fake: fs[1], gate: gate, od: od}

	b := mustNew(t, bs, Options{Mode: ModeSingle, Pins: map[string]int{"game.example": 1}})
	d, err := b.DialUDP(func(mux.Addr, []byte) {})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	game := mux.Addr{ATYP: 3, Host: "game.example", Port: 3478}
	for i := byte(1); i <= 5; i++ {
		d.Send(game, []byte{i})
	}
	close(gate)
	// Immediately race a 6th packet against the queued flush.
	time.Sleep(time.Millisecond)
	d.Send(game, []byte{6})

	waitFor(t, "all 6 ordered datagrams", func() bool {
		od.mu.Lock()
		defer od.mu.Unlock()
		return len(od.order) == 6
	})
	od.mu.Lock()
	defer od.mu.Unlock()
	for i := 0; i < 6; i++ {
		if od.order[i] != byte(i+1) {
			t.Fatalf("out-of-order datagrams: %v", od.order)
		}
	}
}

// Regression for BUG-04: equivalent IPv6 forms must hit the same pin for both
// TCP and UDP, and conflicting IPv6 pins must be rejected by New.
func TestIPv6PinCanonicalizationTCPAndUDP(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{
		Mode: ModeSingle,
		Pins: map[string]int{"0:0:0:0:0:0:0:1": 1},
	})

	// TCP: all equivalent forms of ::1 must route to server 1.
	for _, h := range []string{"::1", "0:0:0:0:0:0:0:1", "0000::1", "[::1]"} {
		if _, err := b.Open(mux.Addr{ATYP: 4, Host: h, Port: 443}, nil); err != nil {
			t.Fatalf("Open(%s): %v", h, err)
		}
	}
	if fs[0].dials != 0 || fs[1].dials != 4 {
		t.Fatalf("TCP IPv6 pin mismatch: s0=%d s1=%d", fs[0].dials, fs[1].dials)
	}

	// UDP: equivalent forms of ::1 must also route to server 1.
	d, err := b.DialUDP(func(mux.Addr, []byte) {})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, h := range []string{"::1", "0:0:0:0:0:0:0:1"} {
		d.Send(mux.Addr{ATYP: 4, Host: h, Port: 53}, []byte("x"))
	}
	waitFor(t, "both IPv6 datagrams on server 1", func() bool { return len(fs[1].sent()) == 2 })
	if len(fs[0].sent()) != 0 {
		t.Fatalf("IPv6 pinned UDP leaked to server 0: %v", fs[0].sent())
	}

	// Conflicting IPv6 pins must be rejected.
	if _, err := New(bs, Options{Pins: map[string]int{"::1": 0, "0:0:0:0:0:0:0:1": 1}}); err == nil {
		t.Fatal("conflicting IPv6 pins accepted by balance.New")
	}
}
