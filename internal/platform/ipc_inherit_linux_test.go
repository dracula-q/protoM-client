//go:build linux && !android

package platform

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestSystemdListenFDsRequiresMatchingPID(t *testing.T) {
	t.Setenv("LISTEN_PID", "1")
	t.Setenv("LISTEN_FDS", "1")
	n, err := SystemdListenFDs()
	if err != nil {
		t.Fatalf("SystemdListenFDs: %v", err)
	}
	if n != 0 {
		t.Fatalf("SystemdListenFDs with foreign LISTEN_PID = %d, want 0", n)
	}
}

func TestInheritedUnixListenerAcceptsPeer(t *testing.T) {
	if os.Getenv("PROTOM_INHERIT_HELPER") == "1" {
		n, err := SystemdListenFDs()
		if err != nil {
			t.Fatalf("child SystemdListenFDs: %v", err)
		}
		if n != 1 {
			t.Fatalf("child LISTEN_FDS = %d, want 1", n)
		}
		ep := os.Getenv("PROTOM_INHERIT_SOCK")
		if os.Getenv("PROTOM_INHERIT_EXPECT") != "" {
			ep = os.Getenv("PROTOM_INHERIT_EXPECT")
		}
		ln, err := listenInheritedIPC(ep, IPCServerOptions{})
		if os.Getenv("PROTOM_INHERIT_MISMATCH") == "1" {
			if err == nil {
				_ = ln.Close()
				t.Fatal("listenInheritedIPC accepted a socket whose path did not match the expected endpoint")
			}
			return
		}
		if err != nil {
			t.Fatalf("listenInheritedIPC: %v", err)
		}
		defer ln.Close()
		UnsetSystemdListenEnv()
		if _, err := ln.AcceptPeer(); err != nil {
			t.Fatalf("AcceptPeer: %v", err)
		}
		return
	}

	dir := t.TempDir()
	sock := filepath.Join(dir, "inherit.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer ln.Close()
	file, err := ln.File()
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	defer file.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedUnixListenerChildReexec$", "-test.v")
	cmd.ExtraFiles = []*os.File{file}
	cmd.Env = append(os.Environ(),
		"PROTOM_INHERIT_SOCK="+sock,
		"LISTEN_FDS=1",
		"PROTOM_INHERIT_REEXEC=1",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var conn net.Conn
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, derr := net.Dial("unix", sock)
		if derr == nil {
			conn = c
			break
		}
		select {
		case err := <-done:
			t.Fatalf("child exited before accept: %v", err)
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
	if conn == nil {
		_ = cmd.Process.Kill()
		t.Fatal("timed out dialing inherited helper socket")
	}
	_ = conn.Close()
	if err := <-done; err != nil {
		t.Fatalf("child inherit test failed: %v", err)
	}
}

func TestInheritedUnixListenerRejectsMismatchedEndpoint(t *testing.T) {
	if os.Getenv("PROTOM_INHERIT_HELPER") == "1" || os.Getenv("PROTOM_INHERIT_REEXEC") == "1" {
		t.Skip("covered by helper reexec")
	}

	dir := t.TempDir()
	sock := filepath.Join(dir, "inherit.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer ln.Close()
	file, err := ln.File()
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	defer file.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedUnixListenerChildReexec$", "-test.v")
	cmd.ExtraFiles = []*os.File{file}
	cmd.Env = append(os.Environ(),
		"PROTOM_INHERIT_SOCK="+sock,
		"PROTOM_INHERIT_EXPECT="+filepath.Join(dir, "other.sock"),
		"PROTOM_INHERIT_MISMATCH=1",
		"LISTEN_FDS=1",
		"PROTOM_INHERIT_REEXEC=1",
	)
	if err := cmd.Run(); err != nil {
		t.Fatalf("mismatched inherited endpoint was not rejected: %v", err)
	}
}

func TestInheritedUnixListenerChildReexec(t *testing.T) {
	if os.Getenv("PROTOM_INHERIT_REEXEC") != "1" {
		t.Skip("parent helper")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"PROTOM_INHERIT_HELPER=1",
		"LISTEN_PID="+strconv.Itoa(os.Getpid()),
		"LISTEN_FDS=1",
		"PROTOM_INHERIT_SOCK="+os.Getenv("PROTOM_INHERIT_SOCK"),
	)
	if err := syscall.Exec(exe, []string{exe, "-test.run=^TestInheritedUnixListenerAcceptsPeer$", "-test.v"}, env); err != nil {
		t.Fatal(err)
	}
}
