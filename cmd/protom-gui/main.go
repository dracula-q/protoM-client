// Command protom-gui launches the native GPU-accelerated Gio desktop client for
// protoM on Linux (amd64) and Windows (amd64).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"gioui.org/app"

	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/gui"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/tunnel"
)

type guiCLIOptions struct {
	stateDir       string
	memoryOnly     bool
	wintunDLL      string
	tunName        string
	tunCIDR        string
	tunDNS         string
	ipv6Policy     tunnel.IPv6Policy
	showVersion    bool
	startMinimized bool
}

func parseGUIArgs(args []string, stderr io.Writer) (guiCLIOptions, int, bool) {
	// Reject raw links, JSON configs, or 64-hex keys BEFORE flag parsing so
	// secrets are never echoed to stderr in flag parse error messages.
	for _, a := range args {
		if desktopshared.LooksLikeSecretArg(a) {
			_, _ = fmt.Fprintln(stderr, "error: refusing raw link, JSON config, or secret key in command-line arguments")
			return guiCLIOptions{}, 2, false
		}
	}

	fs := flag.NewFlagSet("protom-gui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	stateDir := fs.String("state-dir", "", "state directory for encrypted profiles and proxy recovery journal")
	memoryOnly := fs.Bool("memory-only", false, "run with volatile in-memory profile storage only")
	wintunDLL := fs.String("wintun-dll", "", "trusted absolute directory or path to wintun.dll (Windows)")
	tunName := fs.String("tun-name", platform.DefaultTunName, "TUN interface name")
	tunCIDR := fs.String("tun-cidr", platform.DefaultTunIPv4CIDR, "TUN IPv4 CIDR")
	tunDNS := fs.String("tun-dns", platform.DefaultTunDNSIP, "virtual DNS IP inside TUN")
	ipv6Str := fs.String("ipv6", string(tunnel.IPv6Block), "TUN IPv6 policy: block | tunnel")
	showVersion := fs.Bool("version", false, "print protoM version and exit")
	startMinimized := fs.Bool("minimized", false, "start hidden in the system tray when a tray is available")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stderr)
			fs.Usage()
			return guiCLIOptions{}, 0, false
		}
		_, _ = fmt.Fprintf(stderr, "error: flags: %s\n", profiles.RedactError(err))
		return guiCLIOptions{}, 2, false
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "error: unexpected positional arguments")
		return guiCLIOptions{}, 2, false
	}

	ipv6Policy := tunnel.IPv6Policy(strings.TrimSpace(*ipv6Str))
	if ipv6Policy != tunnel.IPv6Block && ipv6Policy != tunnel.IPv6Tunnel {
		_, _ = fmt.Fprintf(stderr, "error: invalid -ipv6 %q (must be block or tunnel)\n", profiles.SanitizeText(*ipv6Str))
		return guiCLIOptions{}, 2, false
	}

	return guiCLIOptions{
		stateDir:       *stateDir,
		memoryOnly:     *memoryOnly,
		wintunDLL:      strings.TrimSpace(*wintunDLL),
		tunName:        *tunName,
		tunCIDR:        *tunCIDR,
		tunDNS:         *tunDNS,
		ipv6Policy:     ipv6Policy,
		showVersion:    *showVersion,
		startMinimized: *startMinimized,
	}, 0, true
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

	opts, exitCode, ok := parseGUIArgs(os.Args[1:], os.Stderr)
	if !ok {
		os.Exit(exitCode)
	}
	if opts.showVersion {
		fmt.Println("protoM", gui.AppVersion())
		return
	}

	backend, err := gui.NewLiveBackend(gui.LiveBackendOptions{
		StateDir:     opts.stateDir,
		MemoryOnly:   opts.memoryOnly,
		WintunDLLDir: opts.wintunDLL,
		TunName:      opts.tunName,
		TunCIDR:      opts.tunCIDR,
		TunDNS:       opts.tunDNS,
		IPv6Policy:   opts.ipv6Policy,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: initialize backend: %s\n", profiles.RedactError(err))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	host := newWindowHost(ctx, backend)
	host.restartArgs = append([]string(nil), os.Args[1:]...)
	go func() {
		code := host.run(opts.startMinimized)
		stop()
		os.Exit(code)
	}()

	app.Main()
}
