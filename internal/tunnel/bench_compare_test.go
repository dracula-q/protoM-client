package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
)

func countOpenFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

func socks5Dial(proxyAddr, targetHost string, targetPort uint16) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", proxyAddr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		c.Close()
		return nil, err
	}
	var g [2]byte
	if _, err := io.ReadFull(c, g[:]); err != nil || g[0] != 5 || g[1] != 0 {
		c.Close()
		return nil, fmt.Errorf("socks5 greeting failed: %v", err)
	}
	ip := net.ParseIP(targetHost).To4()
	req := []byte{5, 1, 0, 1, ip[0], ip[1], ip[2], ip[3], byte(targetPort >> 8), byte(targetPort)}
	if _, err := c.Write(req); err != nil {
		c.Close()
		return nil, err
	}
	var resp [10]byte
	if _, err := io.ReadFull(c, resp[:]); err != nil || resp[1] != 0 {
		c.Close()
		return nil, fmt.Errorf("socks5 connect failed: %v (code %d)", err, resp[1])
	}
	return c, nil
}

// startBenchOrigin serves a tiny framed binary protocol:
// client sends [op:1][len:4 BE]; op=1 downloads `len` bytes, op=2 uploads `len`
// bytes and replies with 1 ack byte, op=3 echoes `len` bytes.
func startBenchOrigin(t *testing.T) (string, uint16) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	payload := make([]byte, 32<<10)
	for i := range payload {
		payload[i] = byte(i * 31)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var hdr [5]byte
				for {
					if _, err := io.ReadFull(c, hdr[:]); err != nil {
						return
					}
					op := hdr[0]
					n := int64(binary.BigEndian.Uint32(hdr[1:5]))
					switch op {
					case 1: // download
						for rem := n; rem > 0; {
							k := min(rem, int64(len(payload)))
							if _, err := c.Write(payload[:k]); err != nil {
								return
							}
							rem -= k
						}
					case 2: // upload
						if _, err := io.CopyN(io.Discard, c, n); err != nil {
							return
						}
						if _, err := c.Write([]byte{1}); err != nil {
							return
						}
					case 3: // echo
						if _, err := io.CopyN(c, c, n); err != nil {
							return
						}
					}
				}
			}(c)
		}
	}()
	ta := ln.Addr().(*net.TCPAddr)
	return ta.IP.String(), uint16(ta.Port)
}

type benchMetrics struct {
	name      string
	ttfb      time.Duration
	p50       time.Duration
	p95       time.Duration
	dlMiBs    float64
	ulMiBs    float64
	idleMiB   float64
	loadMiB   float64
	fdsBefore int
	fdsAfter  int
}

func measurePath(t *testing.T, name string, dial func() (net.Conn, error)) benchMetrics {
	t.Helper()
	runtime.GC()
	var mIdle runtime.MemStats
	runtime.ReadMemStats(&mIdle)

	// 1. Time to first successful transfer (cold/first stream).
	t0 := time.Now()
	c, err := dial()
	if err != nil {
		t.Fatalf("%s first dial: %v", name, err)
	}
	var hdr [5]byte
	hdr[0] = 3
	binary.BigEndian.PutUint32(hdr[1:5], 64)
	msg := make([]byte, 64)
	if _, err := c.Write(append(hdr[:], msg...)); err != nil {
		c.Close()
		t.Fatalf("%s first write: %v", name, err)
	}
	if _, err := io.ReadFull(c, msg); err != nil {
		c.Close()
		t.Fatalf("%s first read: %v", name, err)
	}
	ttfb := time.Since(t0)

	// 2. Median & p95 RTT over 25 sequential 4 KiB round-trips on live stream.
	const rttN = 25
	rtts := make([]time.Duration, 0, rttN)
	ping := make([]byte, 4096)
	pong := make([]byte, 4096)
	hdr[0] = 3
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(ping)))
	for range rttN {
		s := time.Now()
		if _, err := c.Write(hdr[:]); err != nil {
			c.Close()
			t.Fatalf("%s rtt write hdr: %v", name, err)
		}
		if _, err := c.Write(ping); err != nil {
			c.Close()
			t.Fatalf("%s rtt write body: %v", name, err)
		}
		if _, err := io.ReadFull(c, pong); err != nil {
			c.Close()
			t.Fatalf("%s rtt read: %v", name, err)
		}
		rtts = append(rtts, time.Since(s))
	}
	slices.Sort(rtts)
	p50 := rtts[len(rtts)/2]
	p95 := rtts[int(float64(len(rtts)-1)*0.95)]

	// 3. Download 8 MiB.
	const bulkBytes = 8 << 20
	hdr[0] = 1
	binary.BigEndian.PutUint32(hdr[1:5], bulkBytes)
	dlStart := time.Now()
	if _, err := c.Write(hdr[:]); err != nil {
		c.Close()
		t.Fatalf("%s dl req: %v", name, err)
	}
	if _, err := io.CopyN(io.Discard, c, bulkBytes); err != nil {
		c.Close()
		t.Fatalf("%s dl copy: %v", name, err)
	}
	dlDur := time.Since(dlStart)

	var mLoad runtime.MemStats
	runtime.ReadMemStats(&mLoad)

	// 4. Upload 8 MiB.
	hdr[0] = 2
	binary.BigEndian.PutUint32(hdr[1:5], bulkBytes)
	ulChunk := make([]byte, 32<<10)
	ulStart := time.Now()
	if _, err := c.Write(hdr[:]); err != nil {
		c.Close()
		t.Fatalf("%s ul req: %v", name, err)
	}
	for rem := int64(bulkBytes); rem > 0; {
		k := min(rem, int64(len(ulChunk)))
		if _, err := c.Write(ulChunk[:k]); err != nil {
			c.Close()
			t.Fatalf("%s ul write: %v", name, err)
		}
		rem -= k
	}
	var ack [1]byte
	if _, err := io.ReadFull(c, ack[:]); err != nil {
		c.Close()
		t.Fatalf("%s ul ack: %v", name, err)
	}
	ulDur := time.Since(ulStart)
	c.Close()

	return benchMetrics{
		name:    name,
		ttfb:    ttfb,
		p50:     p50,
		p95:     p95,
		dlMiBs:  float64(bulkBytes) / dlDur.Seconds() / (1 << 20),
		ulMiBs:  float64(bulkBytes) / ulDur.Seconds() / (1 << 20),
		idleMiB: float64(mIdle.HeapAlloc) / (1 << 20),
		loadMiB: float64(mLoad.HeapAlloc) / (1 << 20),
	}
}

func TestPerformanceCompareCLIvsLocalvsTUN(t *testing.T) {
	if os.Getenv("PROTOM_BENCH") == "" {
		t.Skip("set PROTOM_BENCH=1 to run CLI vs Local vs TUN performance comparison")
	}

	var secret, psk [32]byte
	var uid [8]byte
	rand.Read(secret[:])
	rand.Read(psk[:])
	rand.Read(uid[:])

	srv, err := testkit.NewServer(testkit.ServerConfig{
		Users:         []testkit.User{{ID: uid, PSK: psk}},
		DialectSecret: secret,
		Epoch:         "bench-2026",
		Listen:        "127.0.0.1:0",
		AllowPrivate:  true,
		NoShield:      true,
		RotBytes:      256 << 20,
		RotSec:        600,
		RotStreams:    64,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	originHost, originPort := startBenchOrigin(t)

	link := config.Link{
		Server:        srv.Addr().String(),
		Epoch:         "bench-2026",
		DialectSecret: secret,
		UserID:        uid,
		PSK:           psk,
		NoShield:      true,
		Name:          "bench",
	}
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		Links:  []string{link.String()},
		Rotation: config.Rotation{
			Bytes:   256 << 20,
			Sec:     600,
			Streams: 64,
		},
	}

	var results []benchMetrics

	// --- Path 1: Baseline CLI binary (protom-client) ---
	{
		dir := t.TempDir()
		cliBin := filepath.Join(dir, "protom-client")
		if out, err := exec.Command("go", "build", "-o", cliBin, "../../cmd/protom-client").CombinedOutput(); err != nil {
			t.Fatalf("build protom-client: %v\n%s", err, out)
		}
		probeLn, _ := net.Listen("tcp", "127.0.0.1:0")
		cliPort := probeLn.Addr().String()
		probeLn.Close()

		cliCfg := *cfg
		cliCfg.SOCKS5 = cliPort
		raw, _ := json.Marshal(cliCfg)
		cfgPath := filepath.Join(dir, "client.json")
		os.WriteFile(cfgPath, raw, 0o600)

		fdsBefore := countOpenFDs()
		cmd := exec.Command(cliBin, "-config", cfgPath)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// Wait for SOCKS5 listener ready.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if tc, err := net.DialTimeout("tcp", cliPort, 100*time.Millisecond); err == nil {
				tc.Close()
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		m := measurePath(t, "CLI (protom-client SOCKS5)", func() (net.Conn, error) {
			return socks5Dial(cliPort, originHost, originPort)
		})
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		time.Sleep(50 * time.Millisecond)
		m.fdsBefore = fdsBefore
		m.fdsAfter = countOpenFDs()
		results = append(results, m)
	}

	// --- Path 2: Desktop Core Engine (ModeLocal SOCKS5) ---
	{
		fdsBefore := countOpenFDs()
		eng := core.NewEngine()
		if _, err := eng.Start(context.Background(), core.StartRequest{
			ProfileID:   "bench",
			ProfileName: "bench",
			Config:      cfg,
			Mode:        core.ModeLocal,
		}); err != nil {
			t.Fatal(err)
		}
		socksAddr := eng.Snapshot().SOCKS5Addr
		m := measurePath(t, "Core Engine (ModeLocal SOCKS5)", func() (net.Conn, error) {
			return socks5Dial(socksAddr, originHost, originPort)
		})
		if err := eng.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		m.fdsBefore = fdsBefore
		m.fdsAfter = countOpenFDs()
		results = append(results, m)
	}

	// --- Path 3: Shared Userspace TUN (gVisor netstack -> core.Engine ModeTUN) ---
	{
		fdsBefore := countOpenFDs()
		tunA, tunB := newMemTunPair(1500)
		cliStack := newClientNetstack(t, tunA, netip.MustParsePrefix("198.18.0.1/30"), netip.Prefix{})

		eng := core.NewEngine()
		if _, err := eng.Start(context.Background(), core.StartRequest{
			ProfileID:          "bench-tun",
			ProfileName:        "bench-tun",
			Config:             cfg,
			Mode:               core.ModeTUN,
			SkipLocalListeners: true,
			TunHook: benchTunHook{
				dev: tunB,
			},
		}); err != nil {
			t.Fatal(err)
		}
		target := virtualAddr(fmt.Sprintf("%s:%d", originHost, originPort))
		m := measurePath(t, "Shared TUN (gVisor netstack)", func() (net.Conn, error) {
			return cliStack.dialTCP(context.Background(), target)
		})
		cliStack.Close()
		if err := eng.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		m.fdsBefore = fdsBefore
		m.fdsAfter = countOpenFDs()
		results = append(results, m)
	}

	t.Logf("\n%-32s | %8s | %8s | %8s | %10s | %10s | %9s | %9s | %s",
		"Path", "TTFB", "p50 RTT", "p95 RTT", "DL MiB/s", "UL MiB/s", "Idle MiB", "Load MiB", "FDs (before->after)")
	for _, r := range results {
		t.Logf("%-32s | %8v | %8v | %8v | %10.1f | %10.1f | %9.2f | %9.2f | %d -> %d",
			r.name, r.ttfb.Round(100*time.Microsecond), r.p50.Round(100*time.Microsecond), r.p95.Round(100*time.Microsecond),
			r.dlMiBs, r.ulMiBs, r.idleMiB, r.loadMiB, r.fdsBefore, r.fdsAfter)
	}
}

type benchTunHook struct {
	dev PacketDevice
}

func (h benchTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	return New(h.dev, testRewriteDialer{inner: req.Balancer}, Config{
		MTU:        1500,
		IPv6Policy: IPv6Block,
		BlockQUIC:  true,
	})
}
