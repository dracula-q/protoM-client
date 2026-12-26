package tunnel

import routeinfo "github.com/dracula-q/protoM/apis/routing"

type dnsCache = routeinfo.DNSCache

func newDNSCache() *dnsCache {
	return routeinfo.NewDNSCache(0)
}
