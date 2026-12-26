package main

import (
	"context"
	"os"
	"testing"
)

func TestWindowHostCapturesExecutablePathAtStartup(t *testing.T) {
	want, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	h := newWindowHost(context.Background(), nil)
	if h.exePath != want {
		t.Fatalf("newWindowHost().exePath = %q, want %q", h.exePath, want)
	}
}
