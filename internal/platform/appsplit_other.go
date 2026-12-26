//go:build !linux && !windows && !android

package platform

import "runtime"

func probePerAppSplitSupport() PerAppSplitCapability {
	return PerAppSplitCapability{
		Supported: false,
		Platform:  runtime.GOOS,
		Mechanism: "unsupported",
		SummaryEN: "Per-application split tunneling is not supported on this operating system.",
		SummaryRU: "Разделение по приложениям не поддерживается в этой операционной системе.",
		Detail:    "No OS-level per-application VPN routing hook is available on this target.",
	}
}
