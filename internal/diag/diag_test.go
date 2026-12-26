package diag_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM/apis/client"
	"github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/internal/diag"
)

func newClientConfig(server string, user testkit.User, secret [32]byte, epoch string) client.ClientConfig {
	link := profile.Link{
		Server:        server,
		Epoch:         epoch,
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: secret,
	}
	return client.Configure(link, nil, client.Hooks{}, nil)
}

func startServer(t *testing.T, udp bool) (*testkit.Server, testkit.User, [32]byte, client.ClientConfig) {
	t.Helper()
	var u testkit.User
	if _, err := rand.Read(u.ID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(u.PSK[:]); err != nil {
		t.Fatal(err)
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	cfg := testkit.ServerConfig{
		Users: []testkit.User{u}, DialectSecret: secret, Epoch: "diag", Listen: "127.0.0.1:0",
		StrangerMin: time.Minute, StrangerMax: time.Minute,
	}
	if udp {
		cfg.UDPListen = "127.0.0.1:0"
	}
	srv, err := testkit.NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	return srv, u, secret, newClientConfig(srv.Addr().String(), u, secret, "diag")
}

var quick = diag.Options{StepTimeout: 10 * time.Second, Downloads: []int{16 << 10, 256 << 10}, Uploads: []int{64 << 10}}

func TestHealthyPath(t *testing.T) {
	_, _, _, cfg := startServer(t, true)
	var out bytes.Buffer
	r := diag.Run(diag.Target{Name: "s", Cfg: cfg}, quick, &out)
	if !r.Connected || r.CutDownload != 0 || r.CutUpload != 0 || !r.UDPDirect || r.UDPAnswered != r.UDPSent {
		t.Fatalf("%+v\n%s", r, out.String())
	}
	for _, size := range []int{256, 1000, 1350} {
		if !strings.Contains(out.String(), fmt.Sprintf("udp size %d B: upload 10/10, download 10/10", size)) {
			t.Fatalf("missing size result: %s", out.String())
		}
	}

	if r.Throughput <= 0 {
		t.Fatalf("no throughput: %+v", r)
	}
}

func TestUnreachableServer(t *testing.T) {
	srv, u, secret, _ := startServer(t, false)
	var wrongPSK [32]byte
	copy(wrongPSK[:], u.PSK[:])
	wrongPSK[0] ^= 0xff
	cfg := newClientConfig(srv.Addr().String(), testkit.User{ID: u.ID, PSK: wrongPSK}, secret, "diag")
	cfg.ConnectTimeout = 300 * time.Millisecond
	var out bytes.Buffer
	r := diag.Run(diag.Target{Name: "s", Cfg: cfg}, quick, &out)
	if r.Connected || r.Cut || r.CutDownload != 0 || r.CutUpload != 0 || r.Throughput != 0 || r.UDPSent != 0 || r.UDPAnswered != 0 {
		t.Fatalf("unexpected unreachable result: %+v\n%s", r, out.String())
	}
	if !strings.Contains(out.String(), "clock") {
		t.Fatalf("no hint about causes:\n%s", out.String())
	}
}

func TestNoUDPPortIsReported(t *testing.T) {
	_, _, _, cfg := startServer(t, false)
	var out bytes.Buffer
	r := diag.Run(diag.Target{Name: "s", Cfg: cfg}, quick, &out)
	if !r.Connected || r.UDPDirect || !strings.Contains(out.String(), "tunnel") {
		t.Fatalf("%+v\n%s", r, out.String())
	}
}

func TestCutIsMeasured(t *testing.T) {
	srv, u, secret, cfg := startServer(t, false)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const cutAt = 64 << 10
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				u, err := net.Dial("tcp", srv.Addr().String())
				if err != nil {
					return
				}
				defer u.Close()
				var total atomic.Int64
				pump := func(dst, src net.Conn) {
					buf := make([]byte, 4096)
					for {
						n, err := src.Read(buf)
						if total.Add(int64(n)) > cutAt {
							c.(*net.TCPConn).SetLinger(0)
							c.Close()
							u.Close()
							return
						}
						if n > 0 {
							dst.Write(buf[:n])
						}
						if err != nil {
							return
						}
					}
				}
				go pump(u, c)
				pump(c, u)
			}()
		}
	}()
	cfg = newClientConfig(ln.Addr().String(), u, secret, "diag")
	var out bytes.Buffer
	r := diag.Run(diag.Target{Name: "s", Cfg: cfg}, quick, &out)
	if !r.Connected {
		t.Fatalf("not connected\n%+v\n%s", r, out.String())
	}
	if r.CutDownload <= 0 || r.CutDownload > cutAt {
		t.Fatalf("cut measured at %d, real %d\n%s", r.CutDownload, cutAt, out.String())
	}
	if !strings.Contains(out.String(), "CUT") || !strings.Contains(out.String(), "live streams do not move") {
		t.Fatalf("report misses the cut or its limit:\n%s", out.String())
	}
}

func TestCancelledContextStopsRun(t *testing.T) {
	_, _, _, cfg := startServer(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	r := diag.RunContext(ctx, diag.Target{Name: "s", Cfg: cfg}, quick, &out)
	if r.Connected || r.Throughput != 0 || r.Cut || r.UDPSent != 0 || r.UDPAnswered != 0 {
		t.Fatalf("cancelled run reported success: %+v", r)
	}
	if !strings.Contains(out.String(), "FAILED") {
		t.Fatalf("missing failure report: %s", out.String())
	}
}

type cancelOnWrite struct {
	buf    bytes.Buffer
	match  string
	cancel context.CancelFunc
}

func (w *cancelOnWrite) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if strings.Contains(string(p), w.match) {
		w.cancel()
	}
	return n, err
}

func TestCancellationAfterConnectDoesNotClaimFullDiagnostics(t *testing.T) {
	_, _, _, cfg := startServer(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &cancelOnWrite{match: "connect: ok", cancel: cancel}
	r := diag.RunContext(ctx, diag.Target{Name: "s", Cfg: cfg}, quick, w)
	if !r.Connected {
		t.Fatalf("expected connected result before cancellation: %+v\n%s", r, w.buf.String())
	}
	if r.Throughput != 0 || r.Cut || r.UDPAnswered != 0 || r.UDPSent != 0 || r.CutDownload != 0 || r.CutUpload != 0 {
		t.Fatalf("cancelled run claimed completed diagnostics: %+v\n%s", r, w.buf.String())
	}
	if strings.Contains(w.buf.String(), "download ") || strings.Contains(w.buf.String(), "upload ") {
		t.Fatalf("cancelled run reported transfer results after cancellation: %s", w.buf.String())
	}
}
