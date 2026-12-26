//go:build windows

package platform

import "testing"

func TestParseWindowsDefaultRoutesSelectLowestMetricAndStopAtPersistent(t *testing.T) {
	v4Sample := `
Active Routes:
Network Destination        Netmask          Gateway       Interface  Metric
          0.0.0.0          0.0.0.0     192.168.50.1    192.168.50.2    281
          0.0.0.0          0.0.0.0       10.0.0.1        10.0.0.5       25
Persistent Routes:
  Network Address          Netmask  Gateway Address  Metric
          0.0.0.0          0.0.0.0      172.16.0.1        1
`
	r4, err := parseWindowsDefaultRouteV4(v4Sample)
	if err != nil {
		t.Fatalf("parseWindowsDefaultRouteV4: %v", err)
	}
	if r4.Gateway != "10.0.0.1" || r4.LocalIP != "10.0.0.5" {
		t.Fatalf("got %+v, want lowest-metric active 10.0.0.1/10.0.0.5", r4)
	}

	ifIdxSample := `
Publish  Type      Met  Prefix                    Idx  Gateway/Interface Name
-------  --------  ---  ------------------------  ---  ------------------------
No       Manual    300  0.0.0.0/0                   9  192.168.50.1
No       Manual     25  0.0.0.0/0                  14  10.0.0.1
`
	idx, ok := parseWindowsDefaultIfIdxV4(ifIdxSample)
	if !ok || idx != 14 {
		t.Fatalf("parseWindowsDefaultIfIdxV4 = (%d, %v), want (14, true)", idx, ok)
	}

	v6Sample := `
Publish  Type      Met  Prefix                    Idx  Gateway/Interface Name
-------  --------  ---  ------------------------  ---  ------------------------
No       Manual    256  ::/0                       12  fe80::1
No       Manual     30  ::/0                       19  fe80::2
`
	r6, ok := parseWindowsDefaultRouteV6(v6Sample)
	if !ok || r6.InterfaceIdx != "19" || r6.Gateway != "fe80::2" {
		t.Fatalf("parseWindowsDefaultRouteV6 = (%+v, %v), want idx=19 gw=fe80::2", r6, ok)
	}
}

func TestWindowsPerAppSplitCapabilityHonestIPHelperExplanation(t *testing.T) {
	cap := PerAppSplitSupport()
	if !cap.Supported || cap.Platform != "windows" {
		t.Fatalf("expected Supported=true Platform=windows, got %+v", cap)
	}
	if cap.Mechanism == "" || cap.SummaryEN == "" || cap.SummaryRU == "" || cap.Detail == "" || cap.DetailRU == "" {
		t.Fatalf("missing Windows IPHelper capability explanation: %+v", cap)
	}
}
