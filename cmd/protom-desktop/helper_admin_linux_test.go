//go:build linux && !android

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestHelperAdminCLIRejectsUnexpectedArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	r := &appRunner{stdout: &stdout, stderr: &stderr}

	if code := r.cmdHelperInstall([]string{"extra"}); code != 2 {
		t.Fatalf("helper install extra args exit = %d, want 2", code)
	}
	if code := r.cmdHelperUninstall([]string{"extra"}); code != 2 {
		t.Fatalf("helper uninstall extra args exit = %d, want 2", code)
	}
	if code := r.cmdHelperInstallStatus([]string{"extra"}); code != 2 {
		t.Fatalf("helper status extra args exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "unexpected arguments") {
		t.Fatalf("stderr = %q, want unexpected arguments", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := r.run(context.Background(), []string{"helper", "status", "extra"}); code != 2 {
		t.Fatalf("run helper status extra args exit = %d, want 2", code)
	}
	if code := r.run(context.Background(), []string{"helper", "install", "extra"}); code != 2 {
		t.Fatalf("run helper install extra args exit = %d, want 2", code)
	}
	if code := r.run(context.Background(), []string{"helper", "uninstall", "extra"}); code != 2 {
		t.Fatalf("run helper uninstall extra args exit = %d, want 2", code)
	}
}
