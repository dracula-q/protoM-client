//go:build linux && !android

package profiles

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	secretToolService = "protom-client"
	secretToolTimeout = 5 * time.Second
)

// linuxSecretService uses GNOME/KDE Secret Service via secret-tool.
type linuxSecretService struct {
	bin string
}

// DefaultSecretBackend probes the Linux Secret Service (GNOME Keyring / KWallet
// via secret-tool). It never falls back to plaintext files on disk.
func DefaultSecretBackend(_ string) (SecretBackend, error) {
	bin, err := exec.LookPath("secret-tool")
	if err != nil {
		return nil, fmt.Errorf("%w: secret-tool not found", ErrSecretStoreUnavailable)
	}
	b := &linuxSecretService{bin: bin}
	if err := b.probe(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSecretStoreUnavailable, err)
	}
	return b, nil
}

func (b *linuxSecretService) Name() string     { return "linux-secret-service" }
func (b *linuxSecretService) Persistent() bool { return true }

// probe verifies that the D-Bus Secret Service daemon is reachable and unlocked
// enough to answer a lookup. A non-zero exit with empty stderr means "item not
// found", which confirms Secret Service is live.
func (b *linuxSecretService) probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.bin, "lookup", "service", secretToolService, "ref", "__protom_probe__")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return errors.New("secret-tool probe timed out")
	}
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
		// Exit code 1 with empty stderr indicates Secret Service responded "not found".
		return nil
	}
	msg := SanitizeText(strings.TrimSpace(stderr.String()))
	if msg == "" {
		msg = "secret service unavailable"
	}
	return errors.New(msg)
}

func (b *linuxSecretService) Get(ref string) ([]byte, error) {
	if err := validateSecretRef(ref); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), secretToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.bin, "lookup", "service", secretToolService, "ref", ref)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%w: secret-tool lookup timed out", ErrSecretStoreUnavailable)
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
			return nil, ErrSecretNotFound
		}
		return nil, fmt.Errorf("%w: secret-tool lookup failed", ErrSecretStoreUnavailable)
	}
	raw, decErr := hex.DecodeString(strings.TrimSpace(stdout.String()))
	if decErr != nil || len(raw) == 0 {
		return nil, errors.New("profiles: corrupted key in secret service")
	}
	return raw, nil
}

func (b *linuxSecretService) Set(ref string, secret []byte) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return errors.New("profiles: empty secret")
	}
	ctx, cancel := context.WithTimeout(context.Background(), secretToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.bin, "store", "--label", "protoM profile "+ref, "service", secretToolService, "ref", ref)
	cmd.Stdin = strings.NewReader(hex.EncodeToString(secret))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: secret-tool store timed out", ErrSecretStoreUnavailable)
		}
		return fmt.Errorf("%w: secret-tool store failed", ErrSecretStoreUnavailable)
	}
	return nil
}

func (b *linuxSecretService) Delete(ref string) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), secretToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.bin, "clear", "service", secretToolService, "ref", ref)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: secret-tool clear timed out", ErrSecretStoreUnavailable)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
			return nil
		}
		return fmt.Errorf("%w: secret-tool clear failed", ErrSecretStoreUnavailable)
	}
	return nil
}
