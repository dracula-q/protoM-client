// Package diag reports server diagnostics through the public protocol SDK.
package diag

import (
	"context"
	"io"
	"time"

	"github.com/dracula-q/protoM/apis/client"
)

// Target is one server to check.
type Target = client.DiagnosticTarget

// Options tunes a run. Zero values are the defaults.
type Options = client.DiagnosticOptions

// Result is the outcome for one server.
type Result struct {
	client.DiagnosticResult
}

// Probe verifies that a single server completes handshake and accepts a check
// stream within ctx, returning the round-trip latency until confirmation.
func Probe(ctx context.Context, cfg client.ClientConfig) (time.Duration, error) {
	return client.Probe(ctx, cfg)
}

// Run runs the full check and writes a report.
func Run(target Target, opt Options, out io.Writer) Result {
	return RunContext(context.Background(), target, opt, out)
}

// RunContext is Run with cancellation support.
func RunContext(ctx context.Context, target Target, opt Options, out io.Writer) Result {
	return Result{DiagnosticResult: client.RunDiagnosticContext(ctx, target, opt, out)}
}
