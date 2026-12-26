package main

import (
	"context"
	"net/netip"

	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/platform"
)

type (
	helperTunUpParams        = desktopshared.HelperTunUpParams
	helperTunStatus          = desktopshared.HelperTunStatus
	helperTunOptions         = desktopshared.HelperTunOptions
	helperBypassUpdateParams = desktopshared.HelperBypassUpdateParams
	helperKillSwitchParams   = desktopshared.HelperKillSwitchParams
	helperKillSwitchStatus   = desktopshared.HelperKillSwitchStatus
	helperTunDevice          = desktopshared.HelperTunDevice
	helperKillSwitchHook     = desktopshared.HelperKillSwitchHook
)

func closeRawFDs(fds []int) {
	desktopshared.CloseRawFDs(fds)
}

func resolveHelperEndpoint(explicit string) (string, error) {
	return desktopshared.ResolveHelperEndpoint(explicit)
}

func isHelperAvailable(explicit string) bool {
	return desktopshared.IsHelperAvailable(explicit)
}

func callHelperTunDown(endpoint string) error {
	return desktopshared.CallHelperTunDown(endpoint)
}

func callHelperUpdateBypass(endpoint string, ips []netip.Addr) error {
	return desktopshared.CallHelperUpdateBypass(endpoint, ips)
}

func callHelperKillSwitch(endpoint, action string, ips []netip.Addr) error {
	return desktopshared.CallHelperKillSwitch(endpoint, action, ips)
}

func callHelperKillSwitchStatus(endpoint string) (bool, error) {
	return desktopshared.CallHelperKillSwitchStatus(endpoint)
}

func newHelperKillSwitchHook(endpoint string) *helperKillSwitchHook {
	return desktopshared.NewHelperKillSwitchHook(endpoint)
}

func openTunViaHelper(ctx context.Context, endpoint string, cfg platform.TunConfig) (platform.TunDevice, error) {
	return desktopshared.OpenHelperTun(ctx, endpoint, cfg)
}

func openTunViaHelperWithOptions(ctx context.Context, endpoint string, cfg platform.TunConfig, opts helperTunOptions) (platform.TunDevice, error) {
	return desktopshared.OpenHelperTunWithOptions(ctx, endpoint, cfg, opts)
}
