//go:build !linux || android

package desktopshared

const (
	HelperInstallCommand   = "_tun-helper-install"
	HelperUninstallCommand = "_tun-helper-uninstall"
)

func LinuxTunHelperUsable() bool { return CanAutoElevateTunHelper() }

func RunHelperInstall([]string) error   { return errHelperAdminUnsupported }
func RunHelperUninstall([]string) error { return errHelperAdminUnsupported }

func runHelperAdminCommand(string, []string) error { return errHelperAdminUnsupported }

func HelperInstallStatus(int) string { return "not supported on this platform" }

type unsupportedAdminError struct{}

func (unsupportedAdminError) Error() string { return "TUN helper install is only supported on Linux" }

var errHelperAdminUnsupported = unsupportedAdminError{}
