package core

import (
	"errors"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

// Validate checks raw profile bytes (single link, multi-line links, or JSON)
// entirely in memory without opening sockets, performing network I/O, or
// modifying OS state. All returned messages are redacted.
func Validate(raw []byte, opts ValidateOptions) ValidationResult {
	imp, err := profiles.ImportRaw(raw, profiles.ImportOptions{
		Name:                opts.Name,
		DefaultSOCKS5:       opts.DefaultSOCKS5,
		AllowEmptySOCKS5:    opts.AllowEmptySOCKS5,
		AllowExternalListen: opts.AllowExternalListen,
	})
	if err != nil {
		var ve *profiles.ValidationError
		if errors.As(err, &ve) {
			return ValidationResult{
				Valid:   false,
				Code:    string(ve.Code),
				Field:   ve.Field,
				Message: profiles.SanitizeText(ve.Message),
			}
		}
		return ValidationResult{
			Valid:   false,
			Code:    string(profiles.CodeInvalidConfig),
			Message: profiles.RedactError(err),
		}
	}

	balMode := imp.Config.Balance.Mode
	if balMode == "" {
		balMode = "site"
	}
	return ValidationResult{
		Valid: true,
		Summary: ValidationSummary{
			Name:        imp.Name,
			Format:      imp.Format,
			ServerCount: len(imp.Servers),
			ServerNames: imp.ServerNames,
			SOCKS5:      imp.Config.SOCKS5,
			HTTP:        imp.Config.HTTP,
			HasAuth:     imp.HasAuth,
			BalanceMode: balMode,
			BlockQUIC:   imp.Config.QUICBlocked(),
			DisableUDP:  imp.Config.DisableUDP,
		},
	}
}

// Validate performs pure in-memory profile validation (convenience method on Engine).
func (e *Engine) Validate(raw []byte, opts ValidateOptions) ValidationResult {
	return Validate(raw, opts)
}
