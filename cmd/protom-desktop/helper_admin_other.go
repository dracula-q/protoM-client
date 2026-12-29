//go:build !linux || android

package main

func (r *appRunner) cmdHelperInstall([]string) int {
	r.logf("error: helper install is only supported on Linux")
	return 2
}

func (r *appRunner) cmdHelperUninstall([]string) int {
	r.logf("error: helper uninstall is only supported on Linux")
	return 2
}

func (r *appRunner) cmdHelperInstallStatus([]string) int {
	r.logf("error: helper status is only supported on Linux")
	return 2
}
