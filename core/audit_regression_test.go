package core_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

type noopProxyHook struct{}

func (noopProxyHook) Apply(context.Context, string, string) error { return nil }
func (noopProxyHook) Restore(context.Context) error               { return nil }

func TestModeSystemProxyRejectsExternalHTTPWhenSkipLocalListeners(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)
	cfg.HTTP = "0.0.0.0:18089"

	eng := core.NewEngine()
	_, err := eng.Start(context.Background(), core.StartRequest{
		Mode:                core.ModeSystemProxy,
		Config:              cfg,
		SkipLocalListeners:  true,
		AllowExternalListen: false,
		SystemProxy:         noopProxyHook{},
	})
	if err == nil {
		_ = eng.Stop(context.Background())
		t.Fatal("expected external HTTP listen rejection in ModeSystemProxy when SkipLocalListeners=true")
	}
	var ce *core.CodedError
	if !errors.As(err, &ce) || ce.Code != string(profiles.CodeExternalListen) {
		t.Fatalf("expected CodedError(%s), got %v", profiles.CodeExternalListen, err)
	}
}

func TestSplitTunnelRejectsInvalidIPv4MappedPrefixBelow96(t *testing.T) {
	cfg := core.SplitTunnelConfig{
		Mode:  core.SplitTunnelExclude,
		CIDRs: []string{"::ffff:192.0.2.0/64"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected SplitTunnelConfig.Validate to reject ::ffff:192.0.2.0/64")
	}
	if _, err := core.NewSplitMatcher(cfg); err == nil {
		t.Fatal("expected NewSplitMatcher to reject ::ffff:192.0.2.0/64")
	}
	// /120 (>= 96) must still unmap cleanly to IPv4 /24.
	okCfg := core.SplitTunnelConfig{
		Mode:  core.SplitTunnelExclude,
		CIDRs: []string{"::ffff:192.0.2.0/120"},
	}
	m, err := core.NewSplitMatcher(okCfg)
	if err != nil {
		t.Fatalf("valid /120 mapped CIDR rejected: %v", err)
	}
	if !m.MatchesIP(netip.MustParseAddr("192.0.2.42")) {
		t.Fatal("expected /120 mapped CIDR to match 192.0.2.42")
	}
}

func TestEngineProbeUnrelatedConfigDoesNotCorruptActiveHealth(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	eng := core.NewEngine()
	sid, err := eng.Start(context.Background(), core.StartRequest{
		Mode:   core.ModeLocal,
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer eng.Stop(context.Background())

	// First probe active config so server 0 is marked ServerOK with latency.
	if res, err := eng.Probe(context.Background(), nil, 0, core.SocketHooks{}); err != nil || !res.Reachable {
		t.Fatalf("active probe failed: res=%+v err=%v", res, err)
	}
	snap1 := eng.Snapshot()
	if snap1.SessionID != sid || len(snap1.Servers) == 0 || snap1.Servers[0].State != core.ServerOK {
		t.Fatalf("expected active server 0 to be ServerOK, got %+v", snap1.Servers)
	}

	// Now probe an unrelated unreachable config; active session health must stay ServerOK.
	badCfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		Links: []string{
			"protom://0102030405060708:00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff@127.0.0.1:1?secret=ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100&epoch=other",
		},
	}
	pctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, _ = eng.Probe(pctx, badCfg, 0, core.SocketHooks{})

	snap2 := eng.Snapshot()
	if snap2.Servers[0].State != core.ServerOK {
		t.Fatalf("unrelated profile probe corrupted active session server 0 state to %s", snap2.Servers[0].State)
	}
}
