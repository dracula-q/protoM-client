//go:build windows

package platform

func probePerAppSplitSupport() PerAppSplitCapability {
	return PerAppSplitCapability{
		Supported:      true,
		Platform:       "windows",
		Mechanism:      "windows-iphelper-pid",
		AlternativesEN: "For elevated Windows services or system DNS Client (svchost.exe), combine per-app rules with domain/CIDR rules or run with Administrator privileges.",
		AlternativesRU: "Для системных служб Windows или системного DNS-клиента (svchost.exe) сочетайте правила по приложениям с правилами доменов/CIDR либо запускайте от имени администратора.",
		SummaryEN:      "Per-application split tunneling is active on Windows desktop via IPHelper TCP/UDP PID table lookup (Local Proxy, System Proxy, and TUN modes).",
		SummaryRU:      "Разделение по приложениям работает на Windows через таблицы сокетов IPHelper и определение PID/пути процесса (в режимах Локальный прокси, Системный прокси и TUN).",
		Detail:         "Matches TCP and UDP flows to local executables using iphlpapi.dll GetExtendedTcpTable/GetExtendedUdpTable (OWNER_PID) and QueryFullProcessImageNameW. Standard user runs cover same-user processes; elevated Windows services and the shared Windows DNS Client service (svchost.exe) may require domain/CIDR rules or Administrator privileges.",
		DetailRU:       "Сопоставляет TCP- и UDP-соединения с исполняемыми файлами через iphlpapi.dll (GetExtendedTcpTable/GetExtendedUdpTable с OWNER_PID) и QueryFullProcessImageNameW. Без прав администратора определяются процессы текущего пользователя; системные службы Windows и общий DNS-клиент (svchost.exe) могут требовать правил по доменам/CIDR или прав администратора.",
	}
}
