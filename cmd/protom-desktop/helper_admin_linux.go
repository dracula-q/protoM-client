//go:build linux && !android

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func (r *appRunner) cmdHelperInstall(args []string) int {
	if len(args) > 0 {
		r.logf("error: unexpected arguments for helper install")
		return 2
	}
	uid := os.Geteuid()
	if uid <= 0 {
		r.logf("error: helper install requires a non-root desktop user")
		return 2
	}
	return r.runHelperAdminPkexec(desktopshared.HelperInstallCommand, uid)
}

func (r *appRunner) cmdHelperUninstall(args []string) int {
	if len(args) > 0 {
		r.logf("error: unexpected arguments for helper uninstall")
		return 2
	}
	uid := os.Geteuid()
	if uid <= 0 {
		r.logf("error: helper uninstall requires a non-root desktop user")
		return 2
	}
	return r.runHelperAdminPkexec(desktopshared.HelperUninstallCommand, uid)
}

func (r *appRunner) cmdHelperInstallStatus(args []string) int {
	if len(args) > 0 {
		r.logf("error: unexpected arguments for helper status")
		return 2
	}
	_, _ = fmt.Fprintln(r.stdout, desktopshared.HelperInstallStatus(os.Geteuid()))
	return 0
}

func (r *appRunner) runHelperAdminPkexec(command string, uid int) int {
	pkexecPath, err := exec.LookPath("pkexec")
	if err != nil {
		r.logf("error: pkexec is required to install or remove the TUN helper")
		return 1
	}
	exe, err := desktopshared.HelperPkexecTarget()
	if err != nil {
		r.logf("error: resolve executable: %s", profiles.RedactError(err))
		return 1
	}
	cmd := exec.Command(pkexecPath, exe, command, "--allow-uid", strconv.Itoa(uid))
	cmd.Stdin = os.Stdin
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
			r.logf("error: administrator authorization cancelled")
			return 1
		}
		r.logf("error: helper %s: %s", command, profiles.RedactError(err))
		return 1
	}
	_, _ = fmt.Fprintln(r.stdout, desktopshared.HelperInstallStatus(uid))
	return 0
}
