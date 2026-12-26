// Command protom-desktop is the unified foreground session manager, profile
// CLI, local IPC controller, and minimal privileged TUN helper for protoM on
// Linux and Windows.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"

	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/appversion"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
)

const maxProfileInputBytes = 4 << 20 // 4 MiB safety cap for --file and stdin

type appRunner struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer

	// Injectable hooks for deterministic unit/integration tests without host
	// keyring, root privileges, or OS proxy mutation. All nil in production.
	secretBackend    profiles.SecretBackend
	proxyDriver      platform.SystemProxyDriver
	openTun          func(cfg platform.TunConfig) (platform.TunDevice, error)
	resolveHost      func(ctx context.Context, host string) ([]netip.Addr, error)
	killSwitchHook   core.KillSwitchHook
	helperKillSwitch desktopshared.KillSwitchController
	watchSleepFn     func(ctx context.Context, onResume func())
	setAutostartFn   func(platform.AutostartOptions, bool) error
	subFetcher       *subscriptions.Fetcher
	updateChecker    *updater.Checker
	currentVersion   string
	executablePath   string

	// onIPCReady is an optional test notification fired once start/helper binds
	// its local IPC listener.
	onIPCReady func(endpoint string)
}

func defaultRunner() *appRunner {
	return &appRunner{
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == desktopshared.AutoHelperCommand {
		if err := desktopshared.RunAutoHelper(); err != nil {
			fmt.Fprintln(os.Stderr, profiles.RedactError(err))
			os.Exit(1)
		}
		return
	}
	desktopshared.RegisterAutoHelper()
	code := defaultRunner().run(context.Background(), os.Args[1:])
	os.Exit(code)
}

func (r *appRunner) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	clean := profiles.SanitizeText(msg)
	_, _ = fmt.Fprintln(r.stderr, clean)
}

func (r *appRunner) writeJSON(v any) error {
	enc := json.NewEncoder(r.stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func (r *appRunner) tunOpener() func(platform.TunConfig) (platform.TunDevice, error) {
	if r.openTun != nil {
		return r.openTun
	}
	return platform.OpenTun
}

func (r *appRunner) run(ctx context.Context, args []string) int {
	for _, a := range args {
		if desktopshared.LooksLikeSecretArg(a) {
			r.logf("error: refusing raw link, JSON config, or secret key in command-line arguments; pass profile data via --file or stdin")
			return 2
		}
	}

	if len(args) == 0 {
		r.printUsage()
		return 2
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "version", "-version", "--version":
		_, _ = fmt.Fprintln(r.stdout, "protoM", appversion.Current())
		return 0
	case "help", "-h", "--help":
		r.printUsage()
		return 0
	case "import":
		return r.cmdImport(rest)
	case "validate":
		return r.cmdValidate(rest)
	case "profiles":
		return r.cmdProfiles(rest)
	case "start":
		return r.cmdStart(ctx, rest)
	case "status":
		return r.cmdStatus(ctx, rest)
	case "stop":
		return r.cmdStop(ctx, rest)
	case "probe":
		return r.cmdProbe(ctx, rest)
	case "diagnose":
		return r.cmdDiagnose(ctx, rest)
	case "kill-switch":
		return r.cmdHelperKillSwitch(rest)
	case "helper":
		return r.cmdHelper(ctx, rest)
	case "sub":
		return r.cmdSub(ctx, rest)
	case "update":
		return r.cmdUpdate(ctx, rest)
	case "settings":
		return r.cmdSettings(rest)
	default:
		r.logf("error: unknown subcommand %q (run 'protom-desktop help')", sub)
		return 2
	}
}

func (r *appRunner) printUsage() {
	_, _ = fmt.Fprintln(r.stderr, `Usage: protom-desktop <command> [flags]

Commands:
  import      Import a profile from --file or stdin into encrypted storage
  validate    Validate a profile from --file or stdin without network or OS changes
  profiles    Manage stored profile metadata (list | show | delete)
  sub         Manage remote profile subscriptions (add | list | update | remove)
  settings    View or update persisted desktop settings (show | set)
  update      Check for or apply verified protoM releases (check | apply)
  start       Start a foreground protoM session (local | system-proxy | tun)
  status      Query the active session snapshot over local IPC
  stop        Stop the active session cleanly over local IPC
  probe       Run a lightweight reachability probe against a profile server
  diagnose    Run an explicit cancellable full diagnostic against a profile server
  kill-switch Query or release a surviving helper block (status | disengage)
  helper      Run the minimal privileged TUN helper over local IPC
  version     Print protoM version`)
}

func resolveStateDir(explicit string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return filepath.Clean(s), nil
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return "", errors.New("cannot determine user config directory; specify --state-dir")
	}
	return filepath.Join(base, "protom"), nil
}

func (r *appRunner) openStore(stateDirFlag string, memoryOnly bool) (*profiles.Store, string, error) {
	if memoryOnly {
		store, err := profiles.OpenStore(profiles.StoreOptions{
			Dir:               "",
			Backend:           profiles.NewMemorySecretBackend(),
			MemoryOnly:        true,
			AllowInMemoryOnly: true,
		})
		if err != nil {
			return nil, "", err
		}
		return store, "", nil
	}
	dir, err := resolveStateDir(stateDirFlag)
	if err != nil {
		return nil, "", err
	}
	store, err := profiles.OpenStore(profiles.StoreOptions{
		Dir:               dir,
		Backend:           r.secretBackend,
		AllowInMemoryOnly: false,
	})
	if err != nil {
		if errors.Is(err, profiles.ErrSecretStoreUnavailable) {
			return nil, "", fmt.Errorf("OS secret store is unavailable (%s); unlock your system keyring/credential store or pass --memory-only for volatile in-memory storage", profiles.RedactError(err))
		}
		return nil, "", err
	}
	return store, dir, nil
}

func (r *appRunner) readProfileBytes(filePath string) ([]byte, error) {
	filePath = strings.TrimSpace(filePath)
	if filePath != "" && filePath != "-" {
		if desktopshared.LooksLikeSecretArg(filePath) {
			return nil, errors.New("--file expects a filesystem path, not inline profile content")
		}
		f, err := os.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("open profile file: %w", err)
		}
		defer f.Close()
		return readBounded(f, maxProfileInputBytes)
	}
	if r.stdin == nil {
		return nil, errors.New("stdin is empty; provide profile data via stdin or --file")
	}
	return readBounded(r.stdin, maxProfileInputBytes)
}

func readBounded(rd io.Reader, maxBytes int64) ([]byte, error) {
	lr := io.LimitReader(rd, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		clear(data)
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		clear(data)
		return nil, fmt.Errorf("input exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	return data, nil
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

type importResultJSON struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Format      string   `json:"format"`
	ServerCount int      `json:"server_count"`
	ServerNames []string `json:"server_names,omitempty"`
	SOCKS5      string   `json:"socks5,omitempty"`
	HTTP        string   `json:"http,omitempty"`
	HasAuth     bool     `json:"has_auth"`
	BalanceMode string   `json:"balance_mode,omitempty"`
	MemoryOnly  bool     `json:"memory_only"`
}

func (r *appRunner) cmdImport(args []string) int {
	fs := newFlagSet("import")
	name := fs.String("name", "", "optional profile display name")
	filePath := fs.String("file", "", "path to link/JSON file (reads stdin when omitted)")
	allowExternal := fs.Bool("allow-external", false, "allow non-loopback SOCKS5/HTTP listen addresses")
	memoryOnly := fs.Bool("memory-only", false, "keep profile in volatile memory only")
	stateDir := fs.String("state-dir", "", "state directory for encrypted profile blobs and metadata")

	if err := fs.Parse(args); err != nil {
		r.logf("error: import flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: import does not accept positional arguments; pass profile data via --file or stdin")
		return 2
	}

	raw, err := r.readProfileBytes(*filePath)
	if err != nil {
		r.logf("error: read input: %s", profiles.RedactError(err))
		return 1
	}
	defer clear(raw)

	impOpts := profiles.ImportOptions{
		Name:                *name,
		AllowExternalListen: *allowExternal,
	}
	imp, err := profiles.ImportRaw(raw, impOpts)
	if err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}
	defer clear(imp.Canonical)

	store, _, err := r.openStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}

	meta, err := store.ImportAndSave(raw, impOpts, profiles.ModeDefaults{
		AllowExternalListen: *allowExternal,
	})
	if err != nil {
		r.logf("error: save profile: %s", profiles.RedactError(err))
		return 1
	}

	balMode := imp.Config.Balance.Mode
	if balMode == "" {
		balMode = "site"
	}
	out := importResultJSON{
		ID:          meta.ID,
		Name:        meta.Name,
		Format:      imp.Format,
		ServerCount: meta.ServerCount,
		ServerNames: meta.ServerNames,
		SOCKS5:      imp.Config.SOCKS5,
		HTTP:        imp.Config.HTTP,
		HasAuth:     meta.HasAuth,
		BalanceMode: balMode,
		MemoryOnly:  store.InMemoryOnly(),
	}
	if err := r.writeJSON(out); err != nil {
		r.logf("error: encode output: %s", profiles.RedactError(err))
		return 1
	}
	return 0
}

func (r *appRunner) cmdValidate(args []string) int {
	fs := newFlagSet("validate")
	filePath := fs.String("file", "", "path to link/JSON file (reads stdin when omitted)")
	allowExternal := fs.Bool("allow-external", false, "allow non-loopback SOCKS5/HTTP listen addresses")

	if err := fs.Parse(args); err != nil {
		r.logf("error: validate flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: validate does not accept positional arguments; pass profile data via --file or stdin")
		return 2
	}

	raw, err := r.readProfileBytes(*filePath)
	if err != nil {
		res := core.ValidationResult{
			Valid:   false,
			Code:    "read_error",
			Field:   "file",
			Message: profiles.RedactError(err),
		}
		_ = r.writeJSON(res)
		return 1
	}
	defer clear(raw)

	res := core.Validate(raw, core.ValidateOptions{
		AllowExternalListen: *allowExternal,
	})
	_ = r.writeJSON(res)
	if !res.Valid {
		return 1
	}
	return 0
}

type profileMetadataView struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	ServerCount  int                   `json:"server_count"`
	ServerNames  []string              `json:"server_names,omitempty"`
	ModeDefaults profiles.ModeDefaults `json:"mode_defaults"`
	HasAuth      bool                  `json:"has_auth"`
	CreatedAt    time.Time             `json:"created_at"`
	UpdatedAt    time.Time             `json:"updated_at"`
}

func toProfileView(m profiles.ProfileMeta) profileMetadataView {
	names := make([]string, len(m.ServerNames))
	for i, n := range m.ServerNames {
		names[i] = profiles.SanitizeText(n)
	}
	return profileMetadataView{
		ID:           m.ID,
		Name:         profiles.SanitizeText(m.Name),
		ServerCount:  m.ServerCount,
		ServerNames:  names,
		ModeDefaults: m.ModeDefaults,
		HasAuth:      m.HasAuth,
		CreatedAt:    m.CreatedAt,
		UpdatedAt:    m.UpdatedAt,
	}
}

func (r *appRunner) cmdProfiles(args []string) int {
	// Support flags before and/or after the sub-action (list | show | delete).
	fs := newFlagSet("profiles")
	id := fs.String("id", "", "profile ID (required for show and delete)")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "use volatile in-memory store")

	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		if err := fs.Parse(args[1:]); err != nil {
			r.logf("error: profiles flags: %s", profiles.RedactError(err))
			return 2
		}
	} else {
		if err := fs.Parse(args); err != nil {
			r.logf("error: profiles flags: %s", profiles.RedactError(err))
			return 2
		}
		if fs.NArg() > 0 {
			action = fs.Arg(0)
			if err := fs.Parse(fs.Args()[1:]); err != nil {
				r.logf("error: profiles flags: %s", profiles.RedactError(err))
				return 2
			}
		}
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for profiles")
		return 2
	}

	store, _, err := r.openStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}

	switch action {
	case "list":
		list := store.List()
		out := make([]profileMetadataView, len(list))
		for i, m := range list {
			out[i] = toProfileView(m)
		}
		if err := r.writeJSON(out); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "show":
		if strings.TrimSpace(*id) == "" {
			r.logf("error: profiles show requires --id ID")
			return 2
		}
		m, err := store.GetMeta(strings.TrimSpace(*id))
		if err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		if err := r.writeJSON(toProfileView(m)); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "delete":
		if strings.TrimSpace(*id) == "" {
			r.logf("error: profiles delete requires --id ID")
			return 2
		}
		targetID := strings.TrimSpace(*id)
		if err := store.Delete(targetID); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		_ = r.writeJSON(map[string]any{"deleted": targetID})
		return 0

	default:
		r.logf("error: unknown profiles action %q (expected list, show, or delete)", action)
		return 2
	}
}

func prettyCompactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return profiles.SanitizeText(string(raw))
	}
	return profiles.SanitizeText(buf.String())
}
