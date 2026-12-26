package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseGUIArgsRejectsSecretsBeforeFlagParse(t *testing.T) {
	hex64 := strings.Repeat("ab", 32)
	cases := []struct {
		name   string
		args   []string
		secret string
	}{
		{
			name:   "raw protom link as unknown flag value",
			args:   []string{"-unknown=protom://secret-payload-xyz"},
			secret: "secret-payload-xyz",
		},
		{
			name:   "raw JSON config",
			args:   []string{`{"psk":"supersecretjsonval","servers":[]}`},
			secret: "supersecretjsonval",
		},
		{
			name:   "64-hex key in unknown flag",
			args:   []string{"--bad-flag=" + hex64},
			secret: hex64,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			_, code, ok := parseGUIArgs(tc.args, &stderr)
			if ok || code != 2 {
				t.Fatalf("parseGUIArgs(%v) = (ok=%v, code=%d), want (false, 2)", tc.args, ok, code)
			}
			if strings.Contains(stderr.String(), tc.secret) {
				t.Fatalf("stderr leaked secret %q: %s", tc.secret, stderr.String())
			}
		})
	}
}

func TestParseGUIArgsValidAndInvalidFlags(t *testing.T) {
	var stderr bytes.Buffer
	opts, code, ok := parseGUIArgs([]string{"-version", "-minimized", "-memory-only"}, &stderr)
	if !ok || code != 0 || !opts.showVersion || !opts.startMinimized || !opts.memoryOnly {
		t.Fatalf("unexpected parse result: opts=%+v code=%d ok=%v stderr=%s", opts, code, ok, stderr.String())
	}

	stderr.Reset()
	if _, code, ok := parseGUIArgs([]string{"-unknown-flag"}, &stderr); ok || code != 2 {
		t.Fatalf("unknown flag = (ok=%v, code=%d), want (false, 2)", ok, code)
	}
}
