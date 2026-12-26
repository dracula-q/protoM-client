package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
)

func TestIsLoopbackListen(t *testing.T) {
	for _, yes := range []string{"127.0.0.1:1080", "127.0.1.1:1080", "[::1]:1080", "localhost:1080", "LOCALHOST:8080"} {
		if !isLoopbackListen(yes) {
			t.Errorf("isLoopbackListen(%q) = false, want true", yes)
		}
	}
	for _, no := range []string{":1080", "0.0.0.0:1080", "[::]:1080", "192.168.1.5:1080", "example.com:1080"} {
		if isLoopbackListen(no) {
			t.Errorf("isLoopbackListen(%q) = true, want false", no)
		}
	}
}

func TestClientTestConfigFlag(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "protom-client")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	link := (config.Link{
		Server:        "127.0.0.1:443",
		Epoch:         "2026-11",
		DialectSecret: [32]byte{1, 2, 3},
		UserID:        [8]byte{4, 5, 6},
		PSK:           [32]byte{7, 8, 9},
		Name:          "srv1",
	}).String()

	good := filepath.Join(dir, "good.json")
	os.WriteFile(good, []byte(`{"socks5":"0.0.0.0:1080","http":"127.0.0.1:8080","links":["`+link+`"]}`), 0o600)
	cmd := exec.Command(bin, "-config", good, "-test-config")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("-test-config on valid config failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "config OK:") {
		t.Fatalf("expected config OK output, got:\n%s", out)
	}
	if !strings.Contains(string(out), "WARNING: socks5 listens on non-loopback") {
		t.Fatalf("expected non-loopback warning, got:\n%s", out)
	}

	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"socks5":"127.0.0.1:1080","http":"127.0.0.1:1080","links":["`+link+`"]}`), 0o600)
	if out, err := exec.Command(bin, "-config", bad, "-test-config").CombinedOutput(); err == nil {
		t.Fatalf("-test-config accepted conflicting config:\n%s", out)
	}
}
