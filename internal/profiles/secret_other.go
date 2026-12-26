//go:build !windows && (!linux || android)

package profiles

// DefaultSecretBackend returns ErrSecretStoreUnavailable on platforms without
// an integrated desktop secret store (such as Android, where the host app
// supplies an Android Keystore-backed SecretBackend, or explicit memory-only).
func DefaultSecretBackend(_ string) (SecretBackend, error) {
	return nil, ErrSecretStoreUnavailable
}
