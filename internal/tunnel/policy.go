package tunnel

import (
	"errors"
	"fmt"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
)

var (
	// ErrUnsupportedDomainPin is returned when TUN mode is configured with domain
	// rules or pins while both DNS hijacking and TLS/HTTP domain sniffing are
	// explicitly disabled (making domain matching impossible in TUN mode).
	ErrUnsupportedDomainPin = errors.New("tunnel: strict domain pin is not supported in TUN mode")

	// ErrUnsupportedTunnelPolicy is returned when TUN mode is started with a
	// strict policy that the active TUN stack/platform cannot enforce.
	ErrUnsupportedTunnelPolicy = errors.New("tunnel: unsupported strict policy in TUN mode")
)

// TunnelPolicyOptions supplies optional routing policy and TUN capability flags
// for pre-flight validation before any OS routes or TUN interfaces are touched.
type TunnelPolicyOptions struct {
	Routing           *core.RoutingConfig
	Router            *core.Router
	SplitTunnel       core.SplitTunnelConfig
	DisableDNSHijack  bool
	DisableSniff      bool
	AppSplitSupported bool
	EnforceAppSplit   bool
}

// ValidateTunnelPolicy validates whether cfg and servers can safely run in TUN
// mode using the unified routing policy (normalizing legacy balance.pin and
// balancer settings). Domain pins are supported in TUN mode via core.Router +
// DNS answer cache + TLS SNI / HTTP Host sniffing; invalid hosts, missing or
// ambiguous servers, and contradictory rules are still rejected before touching
// OS routes.
func ValidateTunnelPolicy(cfg *config.Client, servers []config.Link) error {
	return ValidateTunnelPolicyWithOptions(cfg, servers, TunnelPolicyOptions{})
}

// ValidateTunnelPolicyWithOptions validates cfg, servers, and optional profile
// RoutingConfig / SplitTunnel / TUN capabilities using the exact same unified
// normalization and precedence enforced during a live session.
func ValidateTunnelPolicyWithOptions(cfg *config.Client, servers []config.Link, opts TunnelPolicyOptions) error {
	if cfg == nil {
		return errors.New("tunnel: nil client configuration")
	}

	routingCfg := opts.Routing
	if routingCfg == nil && opts.Router != nil {
		rc := opts.Router.Config()
		routingCfg = &rc
	}

	normCfg, serverNames, err := core.NormalizeRoutingConfig(cfg, servers, routingCfg, opts.SplitTunnel)
	if err != nil {
		return err
	}

	router, err := core.NewRouter(normCfg, serverNames...)
	if err != nil {
		return err
	}

	if router.HasDomainRules() && opts.DisableDNSHijack && opts.DisableSniff {
		return fmt.Errorf(
			"%w: domain routing rules and pins require DNS hijacking or TLS/HTTP domain sniffing in TUN mode",
			ErrUnsupportedDomainPin,
		)
	}

	if opts.EnforceAppSplit && !opts.AppSplitSupported && router.HasStrictAppOnlyRules() {
		return fmt.Errorf(
			"%w: strict per-app routing rules cannot be enforced without platform app attribution",
			ErrUnsupportedTunnelPolicy,
		)
	}

	return nil
}
