package profiles

import (
	"strings"
	"time"
)

// Only profile/layer catch-alls are migrated. Rule, rule-set, app exclusion,
// kill-switch and legacy destination split actions have different semantics.
func vpnProfileFallback(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RouteActionDirect, RouteActionBlock:
		return RouteActionProxy
	default:
		return raw
	}
}

func needsVPNFallback(p ProfileMeta) bool {
	if vpnProfileFallback(p.DefaultRouteAction) != p.DefaultRouteAction {
		return true
	}
	for _, l := range p.RoutingLayers {
		if vpnProfileFallback(l.DefaultRouteAction) != l.DefaultRouteAction {
			return true
		}
	}
	return false
}

// Called only during OpenStore, before the store is exposed. Re-read under
// the exclusive lock so a concurrent profile save cannot be overwritten.
// The migration is metadata-only: no access to blobs or OS secret storage.
func (s *Store) migrateVPNFallbacks() error {
	found := false
	for _, p := range s.index.Profiles {
		if needsVPNFallback(p) {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	unlock, err := s.lockExclusive()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.loadIndexLocked(); err != nil {
		return err
	}
	next := s.cloneIndexLocked()
	changed := false
	for i := range next.Profiles {
		p := &next.Profiles[i]
		if !needsVPNFallback(*p) {
			continue
		}
		if act := vpnProfileFallback(p.DefaultRouteAction); act != p.DefaultRouteAction {
			p.DefaultRouteAction = act
			p.DefaultRouteServerID, p.DefaultRouteServerName = "", ""
		}
		for j := range p.RoutingLayers {
			l := &p.RoutingLayers[j]
			l.DefaultRouteAction = vpnProfileFallback(l.DefaultRouteAction)
		}
		p.SecretVer = p.Revision() + 1
		p.UpdatedAt = time.Now().UTC()
		changed = true
	}
	if !changed {
		return nil
	}
	next.Revision++
	raw, err := s.commitIndexLocked(next)
	if err == nil {
		s.lastIndexRaw, s.index = raw, next
	}
	return err
}
