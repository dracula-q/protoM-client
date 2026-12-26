package profiles

import (
	"regexp"
	"strings"
)

var (
	reProtomLink   = regexp.MustCompile(`(?i)protom://(?:\[REDACTED\]|\[[0-9a-fA-F:]+\]|[^\s"'<>)\]}])+`)
	reKVSecret     = regexp.MustCompile(`(?i)("?(?:password|passwd|psk|dialect_secret|secret|token|proxy-authorization|authorization)"?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'[^']*'|\[REDACTED(?:_[A-Z]+)?\]|[^\s,;}\]]+)`)
	reAuthHeader   = regexp.MustCompile(`(?i)\b(Basic|Bearer)\s+(?:\[REDACTED\]|[^\s"'<>)\]},;]+)`)
	reURLUser      = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@:]+):([^/\s@]+)@`)
	reURLTokenUser = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@:]+)@`)
)

// SanitizeText strips protoM links, 64-hex keys/secrets, 16-hex user IDs,
// auth headers, URL credentials, and password/secret key-value pairs so
// sensitive material never leaks into errors, logs, snapshots, or events.
func SanitizeText(s string) string {
	if s == "" {
		return ""
	}
	out := reProtomLink.ReplaceAllString(s, "protom://[REDACTED]")
	out = reURLUser.ReplaceAllString(out, "${1}[REDACTED]:[REDACTED]@")
	out = reURLTokenUser.ReplaceAllString(out, "${1}[REDACTED]@")
	out = reAuthHeader.ReplaceAllString(out, "$1 [REDACTED]")
	out = reKVSecret.ReplaceAllString(out, `${1}"[REDACTED]"`)
	out = redactHexRuns(out)
	return out
}

// SanitizeWithSecrets runs SanitizeText and also scrubs any explicit secret
// values (such as configured local proxy passwords) from the output.
func SanitizeWithSecrets(s string, secrets ...string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, sec := range secrets {
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return SanitizeText(out)
}

// RedactError returns a redacted string representation of err, or "" if err is nil.
func RedactError(err error) string {
	if err == nil {
		return ""
	}
	return SanitizeText(err.Error())
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isASCIIAlphaNum(b byte) bool {
	return isHexByte(b) || (b >= 'g' && b <= 'z') || (b >= 'G' && b <= 'Z')
}

// redactHexRuns replaces standalone 64-hex (32-byte key/PSK/dialect secret)
// and 16-hex (8-byte user ID) runs with fixed placeholders.
func redactHexRuns(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		if !isHexByte(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		start := i
		for i < n && isHexByte(s[i]) {
			i++
		}
		runLen := i - start
		// Ensure the hex run is not embedded inside a larger alphanumeric word
		// (e.g., "g".."z" right before/after a 16-hex run).
		leftBoundary := start == 0 || !isASCIIAlphaNum(s[start-1])
		rightBoundary := i == n || !isASCIIAlphaNum(s[i])
		if leftBoundary && rightBoundary {
			switch runLen {
			case 64:
				b.WriteString("[REDACTED_KEY]")
				continue
			case 16:
				b.WriteString("[REDACTED_ID]")
				continue
			}
		}
		b.WriteString(s[start:i])
	}
	return b.String()
}
