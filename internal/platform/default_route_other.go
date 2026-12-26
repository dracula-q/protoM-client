//go:build (!linux && !windows) || android

package platform

// DefaultRoutesFingerprint returns an empty string on platforms without
// desktop default-route polling.
func DefaultRoutesFingerprint(_ string) string {
	return ""
}
