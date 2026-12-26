package main

import (
	"context"
	"net/netip"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
)

type bypassRouteUpdater = desktopshared.BypassRouteUpdater
type serverAddrCache = desktopshared.ServerAddrCache

func newServerAddrCache(servers []config.Link, resolver func(ctx context.Context, host string) ([]netip.Addr, error)) *serverAddrCache {
	return desktopshared.NewServerAddrCache(servers, resolver)
}

func watchNetworkChanges(ctx context.Context, excludeIfName string, interval time.Duration, onChange func(context.Context)) {
	desktopshared.WatchNetworkChanges(ctx, excludeIfName, interval, onChange)
}
