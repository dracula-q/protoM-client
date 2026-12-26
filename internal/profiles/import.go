package profiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	netx "github.com/dracula-q/protoM/apis/network"
	config "github.com/dracula-q/protoM/apis/profile"
)

// DefaultSOCKS5Listen is the default local SOCKS5 address assigned when
// importing a single protom:// link or a multi-line list of links.
const DefaultSOCKS5Listen = "127.0.0.1:1080"

// ErrorCode classifies structured profile import and validation errors.
type ErrorCode string

const (
	CodeEmpty           ErrorCode = "empty"
	CodeInvalidJSON     ErrorCode = "invalid_json"
	CodeDuplicateKey    ErrorCode = "duplicate_key"
	CodeUnknownField    ErrorCode = "unknown_field"
	CodeInvalidLink     ErrorCode = "invalid_link"
	CodeInvalidConfig   ErrorCode = "invalid_config"
	CodeExternalListen  ErrorCode = "external_listen"
	CodeListenConflict  ErrorCode = "listen_conflict"
	CodeInvalidAuth     ErrorCode = "invalid_auth"
	CodeInvalidBalance  ErrorCode = "invalid_balance"
	CodeInvalidRotation ErrorCode = "invalid_rotation"
	CodeSecretStore     ErrorCode = "secret_store_unavailable"
)

// ValidationError is a structured, secret-redacted error returned by ImportRaw
// and validation checks.
type ValidationError struct {
	Code    ErrorCode `json:"code"`
	Field   string    `json:"field,omitempty"`
	Message string    `json:"message"`
}

func (e *ValidationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Field != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Field, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// ImportOptions controls in-memory profile import and validation.
type ImportOptions struct {
	// Name overrides the derived display name when non-empty.
	Name string
	// DefaultSOCKS5 overrides the default SOCKS5 listen address (127.0.0.1:1080)
	// for single/multi-link imports.
	DefaultSOCKS5 string
	// AllowEmptySOCKS5 allows omitting socks5 (used for TUN-only profiles).
	// When true and DefaultSOCKS5 is empty on a link import, socks5 is left empty.
	AllowEmptySOCKS5 bool
	// AllowExternalListen permits non-loopback socks5/http listen addresses.
	// When false (default), any non-loopback listen address is rejected with
	// CodeExternalListen.
	AllowExternalListen bool
	// SubscriptionID optionally tags the profile as managed by a subscription.
	// Empty means a manually imported profile.
	SubscriptionID string
}

// ImportedProfile is the validated in-memory result of ImportRaw.
type ImportedProfile struct {
	Name        string
	Format      string // "link", "links", or "json"
	Config      *config.Client
	Servers     []config.Link
	ServerNames []string
	Canonical   []byte // normalized JSON representation to encrypt at rest
	HasAuth     bool
}

// IsLoopbackListen reports whether addr binds to a loopback interface.
func IsLoopbackListen(addr string) bool {
	return netx.IsLoopbackListen(addr)
}

// ImportRaw parses and validates a profile entirely in memory (never writing
// secrets to temporary files). It accepts:
//   - a single protom:// link,
//   - a multi-line list of protom:// links (ignoring blank lines), or
//   - a full client JSON configuration (validated with config.ParseClientJSON rules).
func ImportRaw(raw []byte, opts ImportOptions) (*ImportedProfile, error) {
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return nil, &ValidationError{
			Code:    CodeEmpty,
			Field:   "input",
			Message: "profile input is empty",
		}
	}

	var (
		cfg    *config.Client
		format string
		err    error
	)

	if trimmed[0] == '{' {
		format = "json"
		if opts.AllowEmptySOCKS5 {
			cfg, err = config.ParseClientJSONWithOptions(trimmed, false)
		} else {
			cfg, err = config.ParseClientJSON(trimmed)
		}
		if err != nil {
			return nil, classifyConfigError(err, nil)
		}
	} else {
		lines := splitNonEmptyLines(string(trimmed))
		if len(lines) == 0 {
			return nil, &ValidationError{
				Code:    CodeEmpty,
				Field:   "input",
				Message: "profile input is empty",
			}
		}
		if len(lines) == 1 {
			format = "link"
		} else {
			format = "links"
		}
		for i, line := range lines {
			if _, perr := config.ParseLink(line); perr != nil {
				return nil, &ValidationError{
					Code:    CodeInvalidLink,
					Field:   fmt.Sprintf("links[%d]", i),
					Message: RedactError(perr),
				}
			}
		}
		socks5Addr := opts.DefaultSOCKS5
		if socks5Addr == "" && !opts.AllowEmptySOCKS5 {
			socks5Addr = DefaultSOCKS5Listen
		}
		cfg = &config.Client{
			SOCKS5: socks5Addr,
			Links:  lines,
		}
		if err := cfg.ValidateWithOptions(!opts.AllowEmptySOCKS5); err != nil {
			return nil, classifyConfigError(err, cfg)
		}
	}

	// Guard against accidentally exposing local proxies on non-loopback interfaces.
	if !opts.AllowExternalListen {
		if cfg.SOCKS5 != "" && !netx.IsLoopbackListen(cfg.SOCKS5) {
			return nil, &ValidationError{
				Code:    CodeExternalListen,
				Field:   "socks5",
				Message: fmt.Sprintf("socks5 listen address %q is not loopback; explicit approval is required", cfg.SOCKS5),
			}
		}
		if cfg.HTTP != "" && !netx.IsLoopbackListen(cfg.HTTP) {
			return nil, &ValidationError{
				Code:    CodeExternalListen,
				Field:   "http",
				Message: fmt.Sprintf("http listen address %q is not loopback; explicit approval is required", cfg.HTTP),
			}
		}
	}

	servers, err := cfg.Servers()
	if err != nil {
		return nil, classifyConfigError(err, cfg)
	}

	serverNames := make([]string, len(servers))
	for i, s := range servers {
		if s.Name != "" {
			serverNames[i] = SanitizeText(s.Name)
		} else {
			serverNames[i] = SanitizeText(s.Server)
		}
	}

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		if len(serverNames) > 0 && serverNames[0] != "" {
			name = serverNames[0]
		} else {
			name = "protoM Profile"
		}
	}
	name = SanitizeText(name)

	canonical, err := json.Marshal(cfg)
	if err != nil {
		return nil, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "config",
			Message: RedactError(err),
		}
	}

	return &ImportedProfile{
		Name:        name,
		Format:      format,
		Config:      cfg,
		Servers:     servers,
		ServerNames: serverNames,
		Canonical:   canonical,
		HasAuth:     cfg.SOCKS5Auth != nil,
	}, nil
}

func splitNonEmptyLines(s string) []string {
	rawLines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

func classifyConfigError(err error, cfg *config.Client) *ValidationError {
	var secrets []string
	if cfg != nil && cfg.SOCKS5Auth != nil && cfg.SOCKS5Auth.Password != "" {
		secrets = append(secrets, cfg.SOCKS5Auth.Password)
	}
	msg := SanitizeWithSecrets(err.Error(), secrets...)
	lower := strings.ToLower(msg)

	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case strings.Contains(lower, "duplicate json key"):
		return &ValidationError{Code: CodeDuplicateKey, Field: "json", Message: msg}
	case strings.Contains(lower, "unknown field"):
		return &ValidationError{Code: CodeUnknownField, Field: "json", Message: msg}
	case errors.As(err, &syntaxErr), errors.As(err, &typeErr), strings.Contains(lower, "unexpected data after json"), strings.Contains(lower, "unexpected eof"):
		return &ValidationError{Code: CodeInvalidJSON, Field: "json", Message: msg}
	case strings.Contains(lower, "conflict on the same listen address"):
		return &ValidationError{Code: CodeListenConflict, Field: "http", Message: msg}
	case strings.Contains(lower, "socks5_auth"):
		return &ValidationError{Code: CodeInvalidAuth, Field: "socks5_auth", Message: msg}
	case strings.Contains(lower, "config: socks5"):
		return &ValidationError{Code: CodeInvalidConfig, Field: "socks5", Message: msg}
	case strings.Contains(lower, "config: http"):
		return &ValidationError{Code: CodeInvalidConfig, Field: "http", Message: msg}
	case strings.Contains(lower, "config: link") || strings.Contains(lower, "config: links"):
		return &ValidationError{Code: CodeInvalidLink, Field: "links", Message: msg}
	case strings.Contains(lower, "balance."):
		return &ValidationError{Code: CodeInvalidBalance, Field: "balance", Message: msg}
	case strings.Contains(lower, "rotation"):
		return &ValidationError{Code: CodeInvalidRotation, Field: "rotation", Message: msg}
	default:
		return &ValidationError{Code: CodeInvalidConfig, Field: "config", Message: msg}
	}
}
