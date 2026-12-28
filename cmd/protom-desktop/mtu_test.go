package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
)

func TestBuildTunConfigAppliesMTU(t *testing.T) {
	cfg, _, err := buildTunConfig(desktopTunOptions{Name: "pm-mtu0", MTU: 1280})
	if err != nil {
		t.Fatalf("buildTunConfig: %v", err)
	}
	if cfg.MTU != 1280 {
		t.Fatalf("TunConfig.MTU = %d, want 1280", cfg.MTU)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("TunConfig.Validate: %v", err)
	}
	cfgDefault, _, err := buildTunConfig(desktopTunOptions{Name: "pm-mtu0"})
	if err != nil {
		t.Fatalf("buildTunConfig default: %v", err)
	}
	if cfgDefault.MTU != platform.DefaultTunMTU {
		t.Fatalf("default TunConfig.MTU = %d, want %d", cfgDefault.MTU, platform.DefaultTunMTU)
	}
}

func TestStartRejectsInvalidTunMTU(t *testing.T) {
	for _, raw := range []string{"575", "65536", "abc"} {
		res := execCLI(context.Background(), nil, "", "start", "--memory-only", "--tun-mtu", raw)
		if res.code != 2 {
			t.Fatalf("start --tun-mtu %s exit = %d, want 2 (stderr=%s)", raw, res.code, res.stderr)
		}
		if !strings.Contains(res.stderr, "tun-mtu") && !strings.Contains(res.stderr, "flags") {
			t.Fatalf("start --tun-mtu %s error missing context: %s", raw, res.stderr)
		}
	}
}

func TestStartTunUsesPersistedMTU(t *testing.T) {
	stateDir := t.TempDir()
	secStore := newTestPersistentSecretBackend()

	st, err := settings.Open(stateDir, false)
	if err != nil {
		t.Fatalf("settings.Open: %v", err)
	}
	if _, err := st.Update(func(s *settings.Settings) error {
		s.DesktopTunMTU = 1280
		return nil
	}); err != nil {
		t.Fatalf("settings.Update: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, settings.FileName)); err != nil {
		t.Fatalf("settings.json not written: %v", err)
	}

	_, _, _, _, user, sec := makeCanaryCredentials()
	l1 := config.Link{Name: "mtu-cli", Server: "127.0.0.1:443", Epoch: currentEpoch(), UserID: user.ID, PSK: user.PSK, DialectSecret: sec}
	profileJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:0","links":[%q]}`, l1.String())
	impRes := execCLI(context.Background(), secStore, profileJSON, "import", "--state-dir", stateDir)
	if impRes.code != 0 {
		t.Fatalf("import failed (%d): %s", impRes.code, impRes.stderr)
	}
	var imp importResultJSON
	if err := json.Unmarshal([]byte(impRes.stdout), &imp); err != nil {
		t.Fatalf("import output: %v (%q)", err, impRes.stdout)
	}

	ipcDir := t.TempDir()
	ctlSock := filepath.Join(ipcDir, "ctl.sock")
	ready := make(chan string, 1)
	var gotMTU atomic.Int32
	var outBuf, errBuf syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runner := &appRunner{
		stdin:         strings.NewReader(""),
		stdout:        &outBuf,
		stderr:        &errBuf,
		secretBackend: secStore,
		onIPCReady:    func(ep string) { ready <- ep },
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			gotMTU.Store(int32(cfg.MTU))
			return newStubTunDevice(cfg.Name, cfg.MTU), nil
		},
	}
	done := make(chan int, 1)
	go func() {
		done <- runner.run(ctx, []string{
			"start", "--profile", imp.ID, "--mode", "tun",
			"--state-dir", stateDir, "--ipc-path", ctlSock,
			"--tun-name", "pm-mtu-cli0",
			"--tun-cidr", "198.18.252.1/30",
			"--tun-dns", "198.18.252.2",
		})
	}()
	select {
	case <-ready:
	case code := <-done:
		t.Fatalf("start --mode tun exit = %d: %s", code, errBuf.String())
	case <-ctx.Done():
		t.Fatalf("timed out waiting for TUN start: %s", errBuf.String())
	}
	if got := gotMTU.Load(); got != 1280 {
		t.Fatalf("persisted TunConfig.MTU = %d, want 1280", got)
	}
	stopResp, serr := platform.CallIPC(context.Background(), ctlSock, platform.IPCRequest{Op: platform.IPCOpStop})
	if serr != nil || !stopResp.OK {
		t.Fatalf("stop failed: err=%v resp=%+v", serr, stopResp)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("start exit = %d, want 0 (%s)", code, errBuf.String())
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for TUN stop: %s", errBuf.String())
	}
}
