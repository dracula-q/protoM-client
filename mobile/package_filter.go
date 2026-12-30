package mobile

import (
	"errors"
	"slices"
	"strings"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

type androidPackageFilter struct {
	profiles.AppSplitConfig
	RequestedApps []string `json:"requested_apps"`
}

func packageNames(list []string) []string {
	out := cleanStringSlice(list)
	slices.Sort(out)
	return out
}

func desiredAndroidPackages(st settings.SplitTunnelSettings) profiles.AppSplitConfig {
	s := normalizeSplitTunnelSettings(st)
	if s.Mode == settings.SplitTunnelDisabled || (s.Mode == settings.SplitTunnelInclude && len(s.Apps) == 0 && len(s.Domains)+len(s.CIDRs) > 0) {
		return profiles.AppSplitConfig{Mode: profiles.AppSplitDisabled}
	}
	apps := slices.DeleteFunc(s.Apps, func(pkg string) bool { return pkg == "dev.protom.client" })
	return profiles.AppSplitConfig{Mode: s.Mode, Apps: apps}
}

func (f androidPackageFilter) agreesWithSettings(st settings.SplitTunnelSettings) bool {
	if f.Mode == "" {
		return true // old bridge does not attest package membership or filter revision
	}
	want := desiredAndroidPackages(st)
	return want.Mode == f.Mode && slices.Equal(packageNames(want.Apps), packageNames(f.RequestedApps))
}

func (c *Controller) vpnPackageFilter(sid uint64) (androidPackageFilter, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sid == 0 || c.activeSessionID != sid {
		return androidPackageFilter{}, false
	}
	f := c.nativeFilter
	f.Apps = slices.Clone(f.Apps)
	f.RequestedApps = slices.Clone(f.RequestedApps)
	return f, true
}

func verifyImportedAppScope(profile, installed profiles.AppSplitConfig) error {
	mode := profile.NormalizedMode()
	if mode == profiles.AppSplitDisabled || (mode == profiles.AppSplitExclude && len(profile.Apps) == 0) {
		return nil
	}
	// A desktop process path or a missing package is not proof of an Android
	// socket owner. Only an identical installed native filter can replace it.
	if mode == installed.Mode && len(profile.Apps) != 0 {
		want := packageNames(profile.Apps)
		if len(want) > 0 && slices.Equal(want, packageNames(installed.Apps)) {
			return nil
		}
	}
	return errors.New("mobile: imported application filter does not match the Android VPN filter; select the same installed packages and mode, or import a profile without the desktop app filter")
}

func validateAndroidProfile(meta profiles.ProfileMeta, installed profiles.AppSplitConfig) error {
	if err := verifyImportedAppScope(meta.AppSplit, installed); err != nil {
		return err
	}
	for _, rr := range meta.RoutingRules {
		// Native filtering admits or excludes a package, but cannot attribute
		// individual packets inside the tunnel to an application rule.
		if rr.Enabled && strings.EqualFold(strings.TrimSpace(rr.MatchType), profiles.RouteMatchApp) {
			return errors.New("mobile: per-process routing rules cannot be enforced on Android; disable the process rule and configure Android package selection")
		}
	}
	return nil
}

// Only an exact package ID and the installed filter can answer membership.
// Labels such as "Google" are not socket attribution. Outside VPN is not a
// guarantee that the OS allows the connection (e.g. always-on lockdown).
func (s mobileRouteCheckScope) outsidePackage(raw string) (core.RouteDecision, bool) {
	app := strings.TrimSpace(raw)
	if s.pending || app == "" || !strings.Contains(app, ".") || strings.ContainsAny(app, " /\\:") {
		return core.RouteDecision{}, false
	}
	listed := slices.Contains(s.filter.Apps, app)
	if (s.filter.Mode == profiles.AppSplitInclude && !listed) || (s.filter.Mode == profiles.AppSplitExclude && listed) {
		return core.RouteDecision{
			Action: core.RouteActionDirect, Outbound: "direct", Reason: "outside_android_vpn", Matched: true,
			ExplanationEN: "This package is outside the installed Android VPN filter. protoM does not receive its connections.",
			ExplanationRU: "Этот пакет за пределами действующего VPN-фильтра Android. Его соединения не поступают в protoM.",
		}, true
	}
	return core.RouteDecision{}, false
}
