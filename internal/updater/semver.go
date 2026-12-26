package updater

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalidVersion is returned when a version string cannot be parsed as semver.
var ErrInvalidVersion = errors.New("updater: invalid semantic version")

// Version represents a parsed semantic version (vMAJOR.MINOR.PATCH[-PRERELEASE][+BUILD]).
type Version struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
	Raw        string
}

// ParseVersion parses a semantic version string, tolerating an optional leading
// "v"/"V" prefix and optional missing patch (e.g. "1.2" -> "1.2.0").
// Bare development strings ("dev", "devel") map to 0.0.0-dev so any release is newer.
func ParseVersion(raw string) (Version, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Version{}, fmt.Errorf("%w: empty version", ErrInvalidVersion)
	}
	lower := strings.ToLower(trimmed)
	if lower == "dev" || lower == "devel" {
		return Version{Major: 0, Minor: 0, Patch: 0, Prerelease: "dev", Raw: trimmed}, nil
	}

	s := trimmed
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	if s == "" {
		return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, raw)
	}

	var build string
	if mainPart, buildPart, hasBuild := strings.Cut(s, "+"); hasBuild {
		if buildPart == "" {
			return Version{}, fmt.Errorf("%w: empty build metadata in %q", ErrInvalidVersion, raw)
		}
		s = mainPart
		build = buildPart
	}

	var prerelease string
	if mainPart, prePart, hasPre := strings.Cut(s, "-"); hasPre {
		if prePart == "" {
			return Version{}, fmt.Errorf("%w: empty prerelease in %q", ErrInvalidVersion, raw)
		}
		s = mainPart
		prerelease = prePart
	}

	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, raw)
	}

	major, err := parseNonNegInt(parts[0])
	if err != nil {
		return Version{}, fmt.Errorf("%w: major in %q", ErrInvalidVersion, raw)
	}
	minor, err := parseNonNegInt(parts[1])
	if err != nil {
		return Version{}, fmt.Errorf("%w: minor in %q", ErrInvalidVersion, raw)
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = parseNonNegInt(parts[2])
		if err != nil {
			return Version{}, fmt.Errorf("%w: patch in %q", ErrInvalidVersion, raw)
		}
	}

	return Version{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: prerelease,
		Build:      build,
		Raw:        trimmed,
	}, nil
}

// CompareVersions compares two version strings according to SemVer 2.0.0 rules.
// It returns:
//   - -1 if current < latest
//   - 0 if current == latest (ignoring +build metadata)
//   - +1 if current > latest
func CompareVersions(current, latest string) int {
	a, errA := ParseVersion(current)
	b, errB := ParseVersion(latest)
	if errA != nil || errB != nil {
		ca := strings.TrimSpace(current)
		cb := strings.TrimSpace(latest)
		if ca == cb {
			return 0
		}
		// Unparseable current (e.g. custom dev string) is treated as older than a valid release.
		if errA != nil && errB == nil {
			return -1
		}
		if errA == nil && errB != nil {
			return 1
		}
		return strings.Compare(ca, cb)
	}

	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	return comparePrerelease(a.Prerelease, b.Prerelease)
}

// IsVersionSkipped reports whether latest matches the user's persisted skipped
// version. Comparison uses Semantic Version equality (optional leading "v",
// missing patch, and +build metadata are ignored; prereleases remain distinct).
func IsVersionSkipped(skipped, latest string) bool {
	skipped = strings.TrimSpace(skipped)
	latest = strings.TrimSpace(latest)
	if skipped == "" || latest == "" {
		return false
	}
	return CompareVersions(skipped, latest) == 0
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	// A normal release has higher precedence than a pre-release.
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}

	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := len(aParts)
	if len(bParts) < n {
		n = len(bParts)
	}

	for i := 0; i < n; i++ {
		ap, bp := aParts[i], bParts[i]
		if ap == bp {
			continue
		}
		ai, aNum := tryNonNegInt(ap)
		bi, bNum := tryNonNegInt(bp)
		switch {
		case aNum && bNum:
			return cmpInt(ai, bi)
		case aNum && !bNum:
			// SemVer 2.0.0 §11.4.3: numeric identifiers always have lower precedence than non-numeric.
			return -1
		case !aNum && bNum:
			return 1
		default:
			return strings.Compare(ap, bp)
		}
	}

	// SemVer 2.0.0 §11.4.4: larger set of pre-release fields has higher precedence.
	return cmpInt(len(aParts), len(bParts))
}

func parseNonNegInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit")
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, errors.New("invalid int")
	}
	return v, nil
}

func tryNonNegInt(s string) (int, bool) {
	v, err := parseNonNegInt(s)
	return v, err == nil
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
