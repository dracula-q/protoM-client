package balance

import (
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

type fakeDatagrams struct {
	f        *fake
	lost     chan struct{}
	loseOnce sync.Once
	closed   bool
}

func (d *fakeDatagrams) Lost() <-chan struct{} { return d.lost }
func (d *fakeDatagrams) lose()                 { d.loseOnce.Do(func() { close(d.lost) }) }

func (d *fakeDatagrams) Send(dst mux.Addr, _ []byte) error {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	d.f.udpSent = append(d.f.udpSent, dst)
	return nil
}
func (d *fakeDatagrams) Close() error {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	d.closed = true
	return nil
}

type fake struct {
	name    string
	mu      sync.Mutex
	down    bool
	dials   int
	used    map[string]int
	udpSent []mux.Addr
	assocs  []*fakeDatagrams
	firsts  [][]byte // first data of each Open
	// hold, if set, makes Open wait for it: a server that is slow to answer.
	hold chan struct{}
}

func (f *fake) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	f.mu.Lock()
	f.dials++
	f.firsts = append(f.firsts, first)
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("unreachable")
	}
	f.used[a.Host]++
	return nil, nil
}

func (f *fake) DialUDP(_ func(mux.Addr, []byte), reportLoss bool) (Datagrams, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dials++
	if f.down {
		return nil, errors.New("unreachable")
	}
	if !reportLoss {
		return nil, errors.New("balancer must ask for loss reports")
	}
	d := &fakeDatagrams{f: f, lost: make(chan struct{})}
	f.assocs = append(f.assocs, d)
	return d, nil
}

// lastAssoc returns the server's newest association.
func (f *fake) lastAssoc() *fakeDatagrams {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.assocs) == 0 {
		return nil
	}
	return f.assocs[len(f.assocs)-1]
}

func (f *fake) counts(site string) (dials, used int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dials, f.used[site]
}

func (f *fake) setDown(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = v
}

func (f *fake) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.udpSent)
}

func (f *fake) Close() {}

func fakes(n int) ([]Backend, []*fake) {
	var bs []Backend
	var fs []*fake
	for i := 0; i < n; i++ {
		f := &fake{name: strconv.Itoa(i), used: map[string]int{}}
		bs = append(bs, f)
		fs = append(fs, f)
	}
	return bs, fs
}

func host(i int) mux.Addr {
	return mux.Addr{ATYP: 3, Host: "site" + strconv.Itoa(i) + ".example", Port: 443}
}

func mustNew(t *testing.T, bs []Backend, opt Options) *Balancer {
	t.Helper()
	b, err := New(bs, opt)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSiteStaysOnOneServer(t *testing.T) {
	bs, fs := fakes(4)
	b := mustNew(t, bs, Options{Mode: ModeSite})
	for i := 0; i < 200; i++ {
		for r := 0; r < 3; r++ {
			if _, err := b.Open(host(i), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 200; i++ {
		holders := 0
		for _, f := range fs {
			if f.used[host(i).Host] > 0 {
				holders++
			}
		}
		if holders != 1 {
			t.Fatalf("site %d on %d servers", i, holders)
		}
	}
	for _, f := range fs {
		if len(f.used) < 20 {
			t.Fatalf("server %s holds only %d of 200 sites", f.name, len(f.used))
		}
	}
	// Subdomains of a site share its server.
	b.Open(mux.Addr{ATYP: 3, Host: "example.org"}, nil)
	b.Open(mux.Addr{ATYP: 3, Host: "cdn.example.org"}, nil)
	for _, f := range fs {
		if (f.used["example.org"] > 0) != (f.used["cdn.example.org"] > 0) {
			t.Fatal("subdomain went to another server")
		}
	}
}

func TestSingleUsesFirstServerThenNext(t *testing.T) {
	bs, fs := fakes(3)
	b := mustNew(t, bs, Options{Mode: ModeSingle})
	for i := 0; i < 50; i++ {
		b.Open(host(i), nil)
	}
	if len(fs[0].used) != 50 || fs[1].dials != 0 || fs[2].dials != 0 {
		t.Fatalf("single mode spread traffic: %d %d %d", fs[0].dials, fs[1].dials, fs[2].dials)
	}
	fs[0].down = true
	for i := 0; i < 20; i++ {
		if _, err := b.Open(host(i), nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(fs[1].used) == 0 || fs[2].dials != 0 {
		t.Fatalf("failover did not go to the next server in order: %d %d", fs[1].dials, fs[2].dials)
	}
}

func TestNoFailoverFailsInsteadOfMoving(t *testing.T) {
	// One server of three is down. Without failover every mode fails the streams
	// that land on it; with failover none fails.
	for _, mode := range []Mode{ModeSingle, ModeSite, ModeRandom} {
		for _, failover := range []bool{true, false} {
			bs, fs := fakes(3)
			b := mustNew(t, bs, Options{Mode: mode, NoFailover: !failover})
			if mode == ModeSingle {
				fs[0].down = true // the one single mode uses
			} else {
				fs[1].down = true
			}
			failed := 0
			for i := 0; i < 60; i++ {
				if _, err := b.Open(host(i), nil); err != nil {
					failed++
				}
			}
			switch {
			case failover && failed > 0:
				t.Errorf("%s with failover: %d of 60 failed", mode, failed)
			case !failover && failed == 0:
				t.Errorf("%s without failover: traffic moved off the down server", mode)
			case !failover && mode == ModeSingle && failed != 60:
				t.Errorf("single without failover: %d of 60 failed, want all", failed)
			}
			if !failover && mode == ModeSingle && (fs[1].dials != 0 || fs[2].dials != 0) {
				t.Error("single without failover tried another server")
			}
		}
	}
}

func TestPinsAreStrictAndCoverSubdomains(t *testing.T) {
	bs, fs := fakes(3)
	b := mustNew(t, bs, Options{Mode: ModeRandom, Pins: map[string]int{"Bank.Example": 2, "10.1.2.3": 1}})
	for i := 0; i < 30; i++ {
		b.Open(mux.Addr{ATYP: 3, Host: "bank.example"}, nil)
		b.Open(mux.Addr{ATYP: 3, Host: "login.bank.example."}, nil)
		b.Open(mux.Addr{ATYP: 1, Host: "10.1.2.3"}, nil)
	}
	if fs[2].used["bank.example"] != 30 || fs[2].used["login.bank.example."] != 30 || fs[1].used["10.1.2.3"] != 30 {
		t.Fatalf("pins not followed: %v %v", fs[2].used, fs[1].used)
	}
	// A name that only ends the same way is not a subdomain.
	b.Open(mux.Addr{ATYP: 3, Host: "notbank.example"}, nil)
	if fs[2].used["notbank.example"] != 0 && len(fs[2].used) > 2 {
		t.Log("notbank.example landed on the pinned server by chance")
	}
	// A dead pinned server fails the stream, with failover on.
	fs[2].down = true
	before := fs[0].dials + fs[1].dials
	if _, err := b.Open(mux.Addr{ATYP: 3, Host: "bank.example"}, nil); err == nil {
		t.Fatal("pinned site moved to another server")
	}
	if fs[0].dials+fs[1].dials != before {
		t.Fatal("another server was tried for a pinned site")
	}
	// Other sites still fail over around the dead server.
	for i := 0; i < 20; i++ {
		if _, err := b.Open(host(i), nil); err != nil {
			t.Fatalf("unpinned site: %v", err)
		}
	}
	if _, err := New(bs, Options{Pins: map[string]int{"x": 3}}); err == nil {
		t.Fatal("pin to a missing server accepted")
	}
}

func TestActiveSubsetAndRandomMode(t *testing.T) {
	bs, fs := fakes(5)
	b := mustNew(t, bs, Options{Mode: ModeRandom, Active: 2})
	for i := 0; i < 400; i++ {
		b.Open(host(i%3), nil)
	}
	used := 0
	for _, f := range fs {
		if f.dials > 0 {
			used++
			if f.dials < 100 {
				t.Fatalf("uneven random split: %d of 400", f.dials)
			}
		}
	}
	if used != 2 {
		t.Fatalf("%d servers used, active is 2", used)
	}
}

func TestFailoverMovesOnlyFailedServersSites(t *testing.T) {
	bs, fs := fakes(4)
	b := mustNew(t, bs, Options{Mode: ModeSite})
	owner := map[int]*fake{}
	for i := 0; i < 300; i++ {
		b.Open(host(i), nil)
		for _, f := range fs {
			if f.used[host(i).Host] > 0 {
				owner[i] = f
			}
		}
	}
	victim := owner[0]
	victim.down = true
	for _, f := range fs {
		f.used = map[string]int{}
	}
	for i := 0; i < 300; i++ {
		if _, err := b.Open(host(i), nil); err != nil {
			t.Fatalf("site %d: %v", i, err)
		}
		if owner[i] != victim && owner[i].used[host(i).Host] == 0 {
			t.Fatalf("site %d moved although its server is alive", i)
		}
	}
}

func TestCooldownSkipsDownServer(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{Mode: ModeRandom})
	clock := time.Now()
	b.now = func() time.Time { return clock }
	fs[0].down = true
	for i := 0; i < 20; i++ {
		if _, err := b.Open(host(i), nil); err != nil {
			t.Fatal(err)
		}
	}
	if fs[0].dials != 1 {
		t.Fatalf("down server tried %d times during its cooldown", fs[0].dials)
	}
	clock = clock.Add(cooldownBase + time.Second)
	for i := 0; i < 20 && fs[0].dials == 1; i++ {
		b.Open(host(i), nil)
	}
	if fs[0].dials != 2 {
		t.Fatalf("not retried after the cooldown: %d", fs[0].dials)
	}
	clock = clock.Add(cooldownBase + time.Second)
	for i := 0; i < 20; i++ {
		b.Open(host(i), nil)
	}
	if fs[0].dials != 2 {
		t.Fatalf("pause did not grow: %d", fs[0].dials)
	}
	fs[0].down = false
	clock = clock.Add(cooldownMax)
	for i := 0; i < 40; i++ {
		b.Open(host(i), nil)
	}
	if len(fs[0].used) == 0 {
		t.Fatal("recovered server gets no traffic")
	}
}

func TestAllDownReturnsError(t *testing.T) {
	bs, fs := fakes(3)
	for _, f := range fs {
		f.down = true
	}
	b := mustNew(t, bs, Options{Mode: ModeSite, Active: 1})
	if _, err := b.Open(host(1), nil); err == nil {
		t.Fatal("no error with every server down")
	}
	for _, f := range fs {
		if f.dials != 1 {
			t.Fatalf("server tried %d times", f.dials)
		}
	}
	if _, err := New(nil, Options{}); err != ErrNoServers {
		t.Fatalf("no backends: %v", err)
	}
	if _, err := New(bs, Options{Mode: "nearest"}); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestSiteKey(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":        "example.com",
		"a.b.example.com":    "example.com",
		"WWW.Example.COM.":   "example.com",
		"bbc.co.uk":          "bbc.co.uk",
		"news.bbc.co.uk":     "bbc.co.uk",
		"localhost":          "localhost",
		"10.0.0.1":           "10.0.0.1",
		"2001:db8::1":        "2001:db8::1",
		"a.example.longname": "example.longname",
	} {
		if got := SiteKey(in); got != want {
			t.Errorf("SiteKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A server that hangs must not hold a stream up for its whole timeout: the next
// server is tried after the hedge delay, and later streams skip the slow one.
func TestSlowServerIsHedged(t *testing.T) {
	bs, fs := fakes(2)
	release := make(chan struct{})
	fs[0].hold = release
	b := mustNew(t, bs, Options{Mode: ModeSingle, HedgeDelay: 30 * time.Millisecond})

	start := time.Now()
	if _, err := b.Open(host(1), nil); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("open waited %v for the hanging server", took)
	}
	if _, used := fs[1].counts("site1.example"); used != 1 {
		t.Fatal("the second server did not take the stream")
	}

	// The hanging server is suspect now: the next stream goes straight on.
	dials, _ := fs[0].counts("")

	if _, err := b.Open(host(2), nil); err != nil {
		t.Fatal(err)
	}
	if after, _ := fs[0].counts(""); after != dials {
		t.Fatal("a suspect server was tried first again")
	}

	// Its late answer clears the suspicion, and single mode returns to it.
	fs[0].mu.Lock()
	fs[0].hold = nil
	fs[0].mu.Unlock()
	close(release)
	waitFor(t, "the late answer", func() bool {
		fs[0].mu.Lock()
		defer fs[0].mu.Unlock()
		return fs[0].used["site1.example"] == 1
	})
	waitFor(t, "recovery", func() bool {
		b.Open(host(3), nil)
		fs[0].mu.Lock()
		defer fs[0].mu.Unlock()
		return fs[0].used["site3.example"] > 0
	})
}

// A failing server hands over at once, without waiting for the hedge delay.
func TestFailureDoesNotWaitForHedge(t *testing.T) {
	bs, fs := fakes(2)
	fs[0].down = true
	b := mustNew(t, bs, Options{Mode: ModeSingle, HedgeDelay: time.Hour})
	start := time.Now()
	if _, err := b.Open(host(1), nil); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a refusing server delayed the stream")
	}
}

// Without failover there is nothing to hedge with: a hanging server hangs.
func TestNoFailoverDoesNotHedge(t *testing.T) {
	bs, fs := fakes(2)
	release := make(chan struct{})
	fs[0].hold = release
	b := mustNew(t, bs, Options{Mode: ModeSingle, NoFailover: true, HedgeDelay: 10 * time.Millisecond})
	done := make(chan struct{})
	go func() { b.Open(host(1), nil); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if dials, _ := fs[1].counts(""); dials != 0 {
		t.Fatal("failover off, but another server was tried")
	}
	close(release)
	<-done
}

func TestReplaySafe(t *testing.T) {
	hello := append([]byte{0x16, 0x03, 0x01, 0x00, 0x05}, 1, 2, 3, 4, 5)
	cases := []struct {
		name string
		b    []byte
		want bool
	}{
		{"client hello", hello, true},
		{"client hello cut short", hello[:7], true},
		{"hello then change cipher spec", append(append([]byte(nil), hello...), 0x14, 0x03, 0x03, 0x00, 0x01, 1), true},
		{"hello then early data", append(append([]byte(nil), hello...), 0x17, 0x03, 0x03, 0x00, 0x01, 1), false},
		{"plain http", []byte("POST /pay HTTP/1.1\r\n\r\n"), false},
		{"too short to tell", []byte{0x16, 0x03}, false},
		{"empty", nil, false},
	}
	for _, c := range cases {
		if got := ReplaySafe(c.b); got != c.want {
			t.Errorf("%s: ReplaySafe = %v, want %v", c.name, got, c.want)
		}
	}
}

// Only replay-safe first data goes out with the open, possibly to several
// servers; anything else waits for a server's answer and goes exactly once.
func TestFirstDataOnlyWhenReplaySafe(t *testing.T) {
	bs, fs := fakes(2)
	release := make(chan struct{})
	fs[0].hold = release
	b := mustNew(t, bs, Options{Mode: ModeSingle, HedgeDelay: 10 * time.Millisecond})
	hello := []byte{0x16, 0x03, 0x01, 0x00, 0x01, 0x01}
	if _, err := b.Open(host(1), hello); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second server", func() bool { _, used := fs[1].counts("site1.example"); return used == 1 })
	fs[1].mu.Lock()
	got := fs[1].firsts[0]
	fs[1].mu.Unlock()
	if string(got) != string(hello) {
		t.Fatal("a hedged open lost the replay-safe first data")
	}
	close(release)

	bs, fs = fakes(1)
	b = mustNew(t, bs, Options{})
	if _, err := b.Open(host(1), []byte("POST /pay HTTP/1.1\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	if fs[0].firsts[0] != nil {
		t.Fatal("data that may act on the target went out with the open")
	}
}

func (f *fake) sent() []mux.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mux.Addr(nil), f.udpSent...)
}

func (f *fake) assocCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.assocs)
}

func udpHost(i int) mux.Addr {
	return mux.Addr{ATYP: 3, Host: "game" + strconv.Itoa(i) + ".example", Port: 3478}
}

// A pinned destination goes to its server only, the rest by mode; a dead pinned
// server is not retried for every datagram.
func TestPinsRouteDatagrams(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{Mode: ModeSingle, Pins: map[string]int{"game.example": 1}})
	now := time.Now()
	b.now = func() time.Time { return now }
	d, err := b.DialUDP(func(mux.Addr, []byte) {})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	game := mux.Addr{ATYP: 3, Host: "game.example", Port: 3478}
	other := mux.Addr{ATYP: 1, Host: "8.8.8.8", Port: 53}
	d.Send(game, nil)
	d.Send(other, nil)
	waitFor(t, "both datagrams", func() bool { return len(fs[0].sent())+len(fs[1].sent()) == 2 })
	if s1, s0 := fs[1].sent(), fs[0].sent(); len(s1) != 1 || s1[0] != game || len(s0) != 1 || s0[0] != other {
		t.Fatalf("datagrams misrouted: %v %v", s0, s1)
	}

	// The pinned server dies: its association is lost, and it refuses new ones.
	fs[1].setDown(true)
	fs[1].lastAssoc().lose()
	waitFor(t, "the loss to be noticed", func() bool { return d.Send(game, nil) != nil })
	dials, _ := fs[1].counts("")
	for i := 0; i < 10; i++ {
		if err := d.Send(game, nil); err == nil {
			t.Fatal("datagram to a dead pinned server reported as sent")
		}
	}
	if after, _ := fs[1].counts(""); after != dials {
		t.Fatalf("dead pinned server dialed %d times for 10 datagrams", after-dials)
	}
	if s0 := fs[0].sent(); len(s0) != 1 {
		t.Fatal("a pinned destination moved to another server")
	}
}

// Datagrams follow the mode per destination: in site mode a destination keeps
// its server and destinations spread; in single mode all go to the first.
func TestDatagramsFollowMode(t *testing.T) {
	for _, mode := range []Mode{ModeSite, ModeRandom, ModeSingle} {
		bs, fs := fakes(3)
		b := mustNew(t, bs, Options{Mode: mode})
		d, err := b.DialUDP(func(mux.Addr, []byte) {})
		if err != nil {
			t.Fatal(err)
		}
		for round := 0; round < 3; round++ {
			for i := 0; i < 30; i++ {
				d.Send(udpHost(i), nil)
			}
		}
		waitFor(t, "90 datagrams", func() bool { return len(fs[0].sent())+len(fs[1].sent())+len(fs[2].sent()) == 90 })
		owner := map[mux.Addr]int{}
		used := 0
		for k, f := range fs {
			sent := f.sent()
			if len(sent) > 0 {
				used++
			}
			for _, a := range sent {
				if prev, ok := owner[a]; ok && prev != k {
					t.Fatalf("%s: %s went to two servers", mode, a.Host)
				}
				owner[a] = k
			}
		}
		switch {
		case mode == ModeSingle && (used != 1 || len(fs[0].sent()) != 90):
			t.Fatalf("single: datagrams used %d servers", used)
		case mode != ModeSingle && used < 3:
			t.Fatalf("%s: 30 destinations used only %d of 3 servers", mode, used)
		}
		d.Close()
	}
}

// Datagrams sent while a server's association opens wait for it, in order.
func TestDatagramsWaitForOpen(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{Mode: ModeSingle, Pins: map[string]int{"game0.example": 1}})
	d, err := b.DialUDP(func(mux.Addr, []byte) {})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 0; i < 5; i++ {
		if err := d.Send(udpHost(0), nil); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "queued datagrams", func() bool { return len(fs[1].sent()) == 5 })
	if fs[1].assocCount() != 1 {
		t.Fatalf("%d associations opened for one server", fs[1].assocCount())
	}
}

// A destination whose server is lost moves to another with failover on.
func TestDatagramsMoveOnLoss(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{Mode: ModeSingle})
	d, err := b.DialUDP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Send(host(1), nil)
	waitFor(t, "the first server", func() bool { return len(fs[0].sent()) == 1 })
	fs[0].setDown(true)
	first := fs[0].lastAssoc()
	first.lose()
	waitFor(t, "datagrams on the second server", func() bool {
		d.Send(host(1), nil)
		return len(fs[1].sent()) > 0
	})
	fs[0].mu.Lock()
	closed := first.closed
	fs[0].mu.Unlock()
	if !closed {
		t.Fatal("the lost association was not closed")
	}
}

// With failover off, a destination comes back on the same server only, after
// the retry pause.
func TestDatagramsStayWithoutFailover(t *testing.T) {
	bs, fs := fakes(2)
	b := mustNew(t, bs, Options{Mode: ModeSingle, NoFailover: true})
	var mu sync.Mutex
	now := time.Now()
	b.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	d, err := b.DialUDP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fs[0].lastAssoc().lose()
	waitFor(t, "the loss to be noticed", func() bool { return d.Send(host(1), nil) != nil })
	mu.Lock()
	now = now.Add(udpRetry + time.Second)
	mu.Unlock()
	waitFor(t, "a new association on the same server", func() bool {
		d.Send(host(1), nil)
		return fs[0].assocCount() == 2
	})
	if fs[1].lastAssoc() != nil {
		t.Fatal("failover off, but datagrams moved to another server")
	}
}

// A destination whose new server fails to open moves on with failover, taking
// its waiting datagrams along.
func TestQueuedDatagramsMoveWhenOpenFails(t *testing.T) {
	bs, fs := fakes(3)
	b := mustNew(t, bs, Options{Mode: ModeSingle})
	d, err := b.DialUDP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fs[0].setDown(true)
	fs[1].setDown(true)
	fs[0].lastAssoc().lose()
	waitFor(t, "the loss", func() bool {
		fs[0].mu.Lock()
		defer fs[0].mu.Unlock()
		return fs[0].assocs[0].closed
	})
	for i := 0; i < 3; i++ {
		d.Send(host(1), nil)
	}
	waitFor(t, "datagrams on the third server", func() bool { return len(fs[2].sent()) == 3 })
}
