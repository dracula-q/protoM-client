package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
)

func TestCLISettingsValidatesBeforeMutatingAutostart(t *testing.T) {
	autostartCalled := false
	var out, errBuf syncBuffer
	r := &appRunner{
		stdin:  strings.NewReader(""),
		stdout: &out,
		stderr: &errBuf,
		setAutostartFn: func(_ platform.AutostartOptions, _ bool) error {
			autostartCalled = true
			return nil
		},
	}

	dir := t.TempDir()
	code := r.run(context.Background(), []string{
		"settings", "set",
		"--state-dir", dir,
		"--autostart=true",
		"--language", "invalid-lang",
	})
	if code != 2 {
		t.Fatalf("expected exit 2 for invalid language, got %d (stderr=%s)", code, errBuf.String())
	}
	if autostartCalled {
		t.Fatal("OS autostart was mutated despite invalid settings flag")
	}

	// Also verify --memory-only rejects --autostart when using real OS autostart hook.
	var out2, errBuf2 syncBuffer
	rReal := &appRunner{
		stdin:  strings.NewReader(""),
		stdout: &out2,
		stderr: &errBuf2,
	}
	if code := rReal.run(context.Background(), []string{"settings", "set", "--memory-only", "--autostart=true"}); code != 2 {
		t.Fatalf("expected exit 2 for --memory-only --autostart, got %d (stderr=%s)", code, errBuf2.String())
	}
}

func auditTestLink(name, server string) string {
	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = byte(0x10 + i)
	}
	for i := range psk {
		psk[i] = byte(0x20 + i)
	}
	for i := range sec {
		sec[i] = byte(0x40 + i)
	}
	return (config.Link{
		Name:          name,
		Server:        server,
		Epoch:         currentEpoch(),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}).String()
}

func TestCLISubAddAdoptsServerProfileUpdateIntervalHeader(t *testing.T) {
	validLink := auditTestLink("Edge", "198.51.100.20:443")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Profile-Update-Interval", "12")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(validLink + "\n"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	var out, errBuf syncBuffer
	r := &appRunner{
		stdin:         strings.NewReader(""),
		stdout:        &out,
		stderr:        &errBuf,
		secretBackend: newTestPersistentSecretBackend(),
		subFetcher:    subscriptions.NewFetcher(srv.Client()),
	}
	code := r.run(context.Background(), []string{
		"sub", "add",
		"--state-dir", dir,
		"--url", srv.URL,
	})
	if code != 0 {
		t.Fatalf("sub add failed with code %d: %s", code, errBuf.String())
	}
	var resp struct {
		Subscription settings.SubscriptionMeta `json:"subscription"`
	}
	if err := json.Unmarshal([]byte(out.String()), &resp); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if resp.Subscription.IntervalHours != 12 {
		t.Fatalf("expected server Profile-Update-Interval=12 to be adopted, got %d", resp.Subscription.IntervalHours)
	}
}

func TestCLIStartIPCStopDuringStartupCancelsCleanly(t *testing.T) {
	validLink := auditTestLink("Node", "vpn.example:443")
	ipcPath := filepath.Join(t.TempDir(), "ctrl.sock")

	resolveStarted := make(chan struct{})
	var out, errBuf syncBuffer
	r := &appRunner{
		stdin:  strings.NewReader(validLink + "\n"),
		stdout: &out,
		stderr: &errBuf,
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			t.Errorf("openTun must not be called after startup is cancelled by IPC stop")
			return nil, context.Canceled
		},
		resolveHost: func(ctx context.Context, host string) ([]netip.Addr, error) {
			select {
			case <-resolveStarted:
			default:
				close(resolveStarted)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	done := make(chan int, 1)
	go func() {
		done <- r.run(context.Background(), []string{
			"start",
			"--memory-only",
			"--mode", "tun",
			"--ipc-path", ipcPath,
		})
	}()

	select {
	case <-resolveStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for startup DNS resolve to begin")
	}

	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := platform.CallIPC(cctx, ipcPath, platform.IPCRequest{
		ID: "stop-1",
		Op: platform.IPCOpStop,
	})
	if err != nil {
		t.Fatalf("CallIPC stop during startup failed: %v", err)
	}
	if !resp.OK {
		t.Fatalf("IPC stop returned error: %s", resp.Error)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cmdStart did not exit after IPC stop during startup")
	}
}
