//go:build android

package platform

func probePerAppSplitSupport() PerAppSplitCapability {
	return PerAppSplitCapability{
		Supported: true,
		Platform:  "android",
		Mechanism: "android-vpnservice",
		SummaryEN: "Kernel UID-based per-app split tunneling is active via Android VpnService.",
		SummaryRU: "Поприложенческое разделение трафика работает на уровне ядра через Android VpnService.",
		Detail:    "Android VpnService.Builder enforces race-free per-package UID routing via addDisallowedApplication (exclude) and addAllowedApplication (include).",
		DetailRU:  "Android VpnService.Builder обеспечивает безгоночную маршрутизацию по UID пакетов на уровне ядра через addDisallowedApplication (исключить) и addAllowedApplication (только выбранные).",
	}
}
