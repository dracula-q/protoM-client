//go:build (!linux || android) && !windows

package platform

type unsupportedProxyDriver struct{}

// DefaultSystemProxyDriver returns an unsupported SystemProxyDriver on
// platforms without desktop system proxy integration.
func DefaultSystemProxyDriver() SystemProxyDriver {
	return unsupportedProxyDriver{}
}

func (unsupportedProxyDriver) Supported() error               { return ErrUnsupported }
func (unsupportedProxyDriver) ReadState() (ProxyState, error) { return ProxyState{}, ErrUnsupported }
func (unsupportedProxyDriver) WriteState(ProxyState) error    { return ErrUnsupported }
