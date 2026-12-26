//go:build linux && !android

package platform

import "os"

func probePerAppSplitSupport() PerAppSplitCapability {
	_, cgErr := os.Stat("/sys/fs/cgroup/cgroup.controllers")
	hasCgroupV2 := cgErr == nil
	_, bpfErr := os.Stat("/sys/fs/bpf")
	hasBPFFS := bpfErr == nil

	return PerAppSplitCapability{
		Supported:      true,
		Platform:       "linux",
		Mechanism:      "linux-sock-diag-proc",
		CgroupV2:       hasCgroupV2,
		BPFFS:          hasBPFFS,
		AlternativesEN: "For root-owned system daemons or stub DNS resolvers, combine per-app rules with domain/CIDR rules or run with elevated privileges.",
		AlternativesRU: "Для системных служб от root или локального системного DNS сочетайте правила по приложениям с правилами доменов/CIDR либо запускайте с повышенными правами.",
		SummaryEN:      "Per-application split tunneling is active on Linux desktop via Netlink SOCK_DIAG and /proc socket-to-PID attribution (Local Proxy, System Proxy, and TUN modes).",
		SummaryRU:      "Разделение по приложениям работает на Linux через Netlink SOCK_DIAG и сопоставление сокетов с процессами в /proc (в режимах Локальный прокси, Системный прокси и TUN).",
		Detail:         "Matches TCP and UDP flows to local executables using kernel NETLINK_SOCK_DIAG (with /proc/net fallback) and cached /proc/<pid>/fd + /proc/<pid>/exe lookup. Without elevated privileges, attribution covers processes owned by the current user; root-owned system daemons and shared system stub DNS resolvers (e.g. systemd-resolved) may require domain/CIDR rules.",
		DetailRU:       "Сопоставляет TCP- и UDP-соединения с исполняемыми файлами через NETLINK_SOCK_DIAG ядра (с резервом /proc/net) и кэшированный поиск /proc/<pid>/fd и /proc/<pid>/exe. При запуске без прав root определяются процессы текущего пользователя; системные демоны от root и общий системный DNS-резолвер (например systemd-resolved) могут требовать правил по доменам/CIDR.",
	}
}
