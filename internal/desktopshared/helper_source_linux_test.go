//go:build linux && !android

package desktopshared

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseHelperSource(t *testing.T) {
	dir := t.TempDir()
	gui := filepath.Join(dir, "protom-gui")
	cli := filepath.Join(dir, "protom-desktop")
	packaged := []byte("#!/bin/sh\nexit 0\n")
	wantHash := fmt.Sprintf("%x", sha256.Sum256(packaged))
	hashFile := func(path string) (string, error) {
		b, err := os.ReadFile(path)
		return fmt.Sprintf("%x", sha256.Sum256(b)), err
	}
	check := func(exe, expected, want string) {
		t.Helper()
		if got := releaseHelperSource(exe, expected, hashFile); got != want {
			t.Fatalf("releaseHelperSource(%s, %q) = %s; want %s", exe, expected, got, want)
		}
	}
	check(gui, wantHash, gui) // companion missing
	stale := []byte("#!/bin/sh\necho 'error: unknown subcommand _tun-helper-install' >&2\nexit 2\n")
	if err := os.WriteFile(cli, stale, 0o700); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(cli, "_tun-helper-install").CombinedOutput() // ordinary uid, test fixture only
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(output), "unknown subcommand") {
		t.Fatalf("fixture did not reproduce a stale CLI: %v %q", err, output)
	}
	check(gui, wantHash, gui) // GUI-only update, old CLI exits 2
	if err := os.WriteFile(cli, packaged, 0o700); err != nil {
		t.Fatal(err)
	}
	check(gui, wantHash, cli)
	check(gui, "", gui) // unstamped dev build
	check(cli, wantHash, cli)
	if err := os.Chmod(cli, 0o600); err != nil {
		t.Fatal(err)
	}
	check(gui, wantHash, gui)
	target := filepath.Join(dir, "elsewhere")
	if err := os.Rename(cli, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, cli); err != nil {
		t.Fatal(err)
	}
	check(gui, wantHash, gui) // even a matching binary through a symlink is not selected
}

func TestHelperStderrDiagnostic(t *testing.T) {
	for _, tc := range []struct{ output, want string }{
		{"error: unknown subcommand \"_tun-helper-install\"", "installer subcommand is missing"},
		{"flag provided but not defined: --irrelevant-secret", "rejected a command-line option"},
		{"panic: irrelevant-secret\ngoroutine 1", "crashed before startup"},
		{"Usage of protom: irrelevant-secret", "rejected its command-line arguments"},
		{"irrelevant-secret", ""},
	} {
		var d helperStderr
		n, err := d.Write([]byte(tc.output))
		if err != nil || n != len(tc.output) {
			t.Fatalf("write: %d, %v", n, err)
		}
		got := d.reason()
		if (tc.want == "" && got != "") || !strings.Contains(got, tc.want) || strings.Contains(got, "secret") {
			t.Errorf("reason() = %q, want safe category %q", got, tc.want)
		}
	}
	var d helperStderr
	long := strings.Repeat("x", 3*len(d.buf))
	n, err := d.Write([]byte(long))
	if err != nil || n != len(long) || d.n != len(d.buf) {
		t.Fatal("the bounded writer must consume all bytes without retaining unbounded output")
	}
}
