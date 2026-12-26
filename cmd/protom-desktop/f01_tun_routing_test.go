package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestF01CLITunDomainRulesThreeExitsExactVsSuffixAndServerRename(t *testing.T) {
	_, _, _, _, user, sec := makeCanaryCredentials()
	mkLink := func(name, addr string) string {
		return (config.Link{
			Name:          name,
			Server:        addr,
			Epoch:         currentEpoch(),
			UserID:        user.ID,
			PSK:           user.PSK,
			DialectSecret: sec,
		}).String()
	}

	stateDir := t.TempDir()
	secStore := newTestPersistentSecretBackend()
	store, err := profiles.OpenStore(profiles.StoreOptions{
		Dir:     stateDir,
		Backend: secStore,
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	warsaw, err := store.AddServerFromLink(mkLink("Warsaw", "127.0.0.1:14431"), "Warsaw", "", nil)
	if err != nil {
		t.Fatalf("AddServer Warsaw: %v", err)
	}
	amsterdam, err := store.AddServerFromLink(mkLink("Amsterdam", "127.0.0.1:14432"), "Amsterdam", "", nil)
	if err != nil {
		t.Fatalf("AddServer Amsterdam: %v", err)
	}
	helsinki, err := store.AddServerFromLink(mkLink("Helsinki", "127.0.0.1:14433"), "Helsinki", "", nil)
	if err != nil {
		t.Fatalf("AddServer Helsinki: %v", err)
	}

	failover := false
	homeProf, err := store.CreateProfile(profiles.ProfileSpec{
		Name:          "Домашний",
		ServerIDs:     []string{warsaw.ID, amsterdam.ID, helsinki.ID},
		BalanceMode:   "single",
		BalanceActive: 1,
		Failover:      &failover,
		RoutingRules: []profiles.RouteRule{
			{
				ID:        "r-exact-warsaw",
				Enabled:   true,
				MatchType: profiles.RouteMatchDomainExact,
				Value:     "only.twitch.tv",
				Action:    profiles.RouteActionServer,
				ServerID:  warsaw.ID,
				Strict:    true,
			},
			{
				ID:        "r-twitch-ams",
				Enabled:   true,
				MatchType: profiles.RouteMatchDomainSuffix,
				Value:     "twitch.tv",
				Action:    profiles.RouteActionServer,
				ServerID:  amsterdam.ID,
				Strict:    true,
			},
			{
				ID:        "r-google-hel",
				Enabled:   true,
				MatchType: profiles.RouteMatchDomainSuffix,
				Value:     "google.com",
				Action:    profiles.RouteActionServer,
				ServerID:  helsinki.ID,
				Strict:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile Home: %v", err)
	}

	// Rename Amsterdam in shared Server Library -> rule must preserve ServerID and resolve new name dynamically!
	if _, err := store.UpdateServer(amsterdam.ID, "", "Amsterdam-NL", nil); err != nil {
		t.Fatalf("UpdateServer rename Amsterdam: %v", err)
	}

	loaded, err := store.Load(homeProf.ID)
	if err != nil {
		t.Fatalf("Load Home after server rename: %v", err)
	}
	if len(loaded.Config.Balance.Pin) != 0 {
		t.Fatalf("expected zero synthesized Balance.Pin entries, got %+v", loaded.Config.Balance.Pin)
	}

	rc := buildDesktopRoutingConfig(loaded.Meta, store.ListRuleSets(), core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled})
	if rc == nil {
		t.Fatal("expected non-nil core.RoutingConfig")
	}
	normRC, srvNames, err := core.NormalizeRoutingConfig(loaded.Config, loaded.Servers, rc, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled})
	if err != nil {
		t.Fatalf("NormalizeRoutingConfig: %v", err)
	}
	router, err := core.NewRouter(normRC, srvNames...)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	// Verify exact vs suffix distinction and dynamic ServerID rename resolution:
	// - only.twitch.tv -> server:Warsaw (exact match wins)
	// - sub.only.twitch.tv -> server:Amsterdam-NL (exact does NOT turn into suffix; falls through to twitch.tv suffix!)
	// - www.google.com -> server:Helsinki
	// - example.org -> proxy (default single Warsaw)
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "only.twitch.tv", Port: 443}); dec.Action != core.ServerAction("Warsaw") {
		t.Fatalf("only.twitch.tv action = %q, want server:Warsaw", dec.Action)
	}
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "sub.only.twitch.tv", Port: 443}); dec.Action != core.ServerAction("Amsterdam-NL") {
		t.Fatalf("sub.only.twitch.tv action = %q, want server:Amsterdam-NL (exact rule must not match subdomains!)", dec.Action)
	}
	if dec := router.Evaluate(core.RouteTarget{Network: "udp", Host: "dns.google.com", Port: 443}); dec.Action != core.ServerAction("Helsinki") {
		t.Fatalf("dns.google.com action = %q, want server:Helsinki", dec.Action)
	}
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "example.org", Port: 443}); dec.Action != core.RouteActionProxy {
		t.Fatalf("example.org action = %q, want proxy", dec.Action)
	}

	// Start full CLI TUN session on this library-backed domain-rule profile and confirm zero ValidateTunnelPolicy rejection!
	ipcDir, err := os.MkdirTemp("", "pm-f01-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	ctlSock := filepath.Join(ipcDir, "f01.sock")

	var tunOpenCalls atomic.Int32
	var outBuf, errBuf syncBuffer
	ready := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runner := &appRunner{
		stdin:         strings.NewReader(""),
		stdout:        &outBuf,
		stderr:        &errBuf,
		secretBackend: secStore,
		onIPCReady:    func(ep string) { ready <- ep },
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			tunOpenCalls.Add(1)
			return newStubTunDevice(cfg.Name, cfg.MTU), nil
		},
	}
	done := make(chan int, 1)
	go func() {
		done <- runner.run(ctx, []string{
			"start", "--profile", homeProf.ID, "--mode", "tun",
			"--state-dir", stateDir, "--ipc-path", ctlSock,
		})
	}()

	select {
	case <-ready:
	case code := <-done:
		t.Fatalf("CLI TUN start rejected domain-rule profile (code=%d): %s", code, errBuf.String())
	case <-ctx.Done():
		t.Fatal("timed out waiting for CLI TUN session")
	}

	if tunOpenCalls.Load() != 1 {
		t.Fatalf("openTun calls = %d, want 1", tunOpenCalls.Load())
	}

	stResp, err := platform.CallIPC(context.Background(), ctlSock, platform.IPCRequest{Op: platform.IPCOpStatus})
	if err != nil || !stResp.OK {
		t.Fatalf("IPC status failed: err=%v resp=%+v", err, stResp)
	}
	var snap core.Snapshot
	if err := json.Unmarshal(stResp.Result, &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snap.State != core.StateRunning || snap.Mode != core.ModeTUN || len(snap.Servers) != 3 {
		t.Fatalf("unexpected CLI TUN snapshot: %+v", snap)
	}

	stopResp, err := platform.CallIPC(context.Background(), ctlSock, platform.IPCRequest{Op: platform.IPCOpStop})
	if err != nil || !stopResp.OK {
		t.Fatalf("IPC stop failed: err=%v resp=%+v", err, stopResp)
	}
	if code := <-done; code != 0 {
		t.Fatalf("CLI TUN exit code = %d, want 0 (%s)", code, errBuf.String())
	}
}
