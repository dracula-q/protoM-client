# Android VPN и локальный SOCKS5

## Фактическая схема DNS

- Android `ProtomVpnService` создаёт TUN с виртуальным DNS `198.18.0.2`
  (IPv4 `198.18.0.1/30`, маршруты `0.0.0.0/0` и `::/0`, MTU из настроек:
  по умолчанию 1500, диапазон 576–65535) и
  передаёт его в `mobile.Controller.StartVPN`; Go-мост по умолчанию
  перехватывает DNS (`HijackDNS`) и направляет upstream на `1.1.1.1:53`.
- В TUN перехватываются UDP и TCP пакеты на порт 53; обычные DNS-запросы
  уходят через туннель protoM до `1.1.1.1:53`. При поддержке на сервере
  DNS-запрос через SOCKS5 передаётся как DNS-over-TCP к тому же резолверу.
- Статические direct IP/CIDR-правила (например LAN DNS-сервер) могут
  вывести DNS напрямую. Исключённые домены DNS **не** обходят: их запросы
  также идут через туннель, а напрямую устанавливается уже соединение к
  полученному IP.
- Имена хостов серверов для bootstrap на Android разрешаются через
  активную физическую сеть (`ConnectivityManager`), а исходящие сокеты
  приложения защищаются `VpnService.protect` и исключаются из VPN.
- Пользовательской настройки DNS/DoH/DoT и списка переопределений нет;
  DoH/DoT как DNS не перехватываются. IPv6 в TUN блокируется: AAAA-ответы
  могут кэшироваться, но IPv6-соединения не открываются. Участок клиент →
  сервер protoM шифруется протоколом, участок сервер → `1.1.1.1:53` —
  обычный DNS.

Документ фиксирует фактический путь Android VPN в текущем клиенте и границы
проверенных утверждений. Он не описывает desktop-режим как изменённый: `Local`
и `System Proxy` продолжают работать самостоятельно.

## Фактический путь запуска

1. `MainActivity` по действию пользователя запускает `ProtomVpnService` с
   `ACTION_START` и `EXTRA_PROFILE_ID` (переключение профиля делает
   `reconnectVpnSession`: остановка текущей сессии, затем новый `ACTION_START`
   с идентификатором выбранного профиля). Автоматическое применение сохранённых
   настроек к уже активной сессии не использует `ACTION_RECONNECT` и не запускает
   остановленный VPN: изменения маршрутизации применяются live-reload, а
   MTU/фильтр приложений/поля подключения — защищённым `reconnectActiveSession`
   с проверкой поколения остановки, совпадения RUNNING-профиля и Kill Switch;
   при ручной остановке или ошибке перезапуск отменяется, последняя правка
   ставится в очередь после нового RUNNING, а при отсутствии активного VPN
   изменение остаётся сохранённым.
2. `ProtomVpnService.startVpnSession(profileId)` строит TUN через
   `VpnService.Builder`: IPv4 `198.18.0.1/30`, маршруты `0.0.0.0/0` и `::/0`,
   DNS `198.18.0.2`, MTU из настроек (по умолчанию 1500, проверяется
   `MtuRules`/Go в диапазоне 576–65535), правила per-app split tunneling
   (`SplitTunnelBuilderHelper`). Полученный дескриптор передаётся в
   `mobile.Controller.startVPN(profileId, fd, mtu, "198.18.0.1/30",
   "198.18.0.2", "block")`, и то же значение получает стек gVisor.
3. `mobile.Controller.StartVPN` загружает сохранённый профиль (включая
   `socks5`/`http` из импорта) и вызывает `core.Engine.Start` с
   `Mode: core.ModeTUN`, `SkipLocalListeners: true`, `TunHook: mobileTunHook`.
   `mobileTunHook` поднимает gVisor netstack с политикой IPv6 `block`;
   IPv6-пакеты захватываются маршрутом `::/0` в TUN и блокируются стеком, а не
   обслуживаются локальным прокси.
4. В `core.Engine.Start` TCP-listener SOCKS5 создаётся только при
   `!req.SkipLocalListeners && cfgCopy.SOCKS5 != ""`, а HTTP — только при
   `(!req.SkipLocalListeners && cfgCopy.HTTP != "") || ModeSystemProxy`.
   Для Android VPN обе ветки ложны, поэтому listener не создаётся и
   `Snapshot().SOCKS5Addr`/`HTTPAddr` остаются пустыми. Флаг
   `AllowExternalListen: true` в мобильном вызове влияет только на проверку
   адресов, когда listener всё же разрешён, и сам listener не запускает.

## Импорт, значения по умолчанию и переключение

- Импорт одиночной ссылки через Android-путь (`ImportWithModeJSON` /
  `ImportProfile`) назначает профилю стандартный `socks5:
  "127.0.0.1:1080"`. Это значение сохраняется в профиле для режимов, где
  локальный прокси действительно нужен, но VPN-путь его игнорирует.
- Явные `socks5`/`http`, включая `127.0.0.1` и `[::1]`, из импортированного
  JSON также не открываются в режиме Android VPN.
- При переключении профиля старый сеанс останавливается, новый стартует через
  тот же `mobile.Controller.StartVPN` с `SkipLocalListeners: true`; старые и
  новые порты профиля не занимаются.

## Что закреплено тестами

- `mobile/vpn_local_listener_test.go`:
  - `TestStartVPNTUNDoesNotOpenLocalSOCKSOrHTTPListeners` — на реальном
    тестовом экземпляре `Controller` с настоящим OS pipe-fd: профиль со
    стандартным `socks5` `127.0.0.1:1080` из импорта, явные IPv4-порты
    `socks5`/`http`, переключение на второй профиль и IPv6-профиль `[::1]`.
    Проверяются отказ TCP-подключения и свобода привязки на `127.0.0.1`,
    `::1`, `localhost`, пустые адреса listener в снимке, а также отсутствие
    адреса входного сервера в локальных выходах mobile (`SnapshotJSON`,
    списки профилей/серверов, детали, логи, соединения, история трафика,
    события).
  - `TestStartVPNTUNLeavesProfileProxyPortsOwnedByOtherListeners` — регресс с
    портами из профиля: на `socks5`/`http` портах заранее работают посторонние
    локальные сервисы. `StartVPN` успешно стартует (не пытается занять порты),
    а подключение к этим портам получает ответ именно этих сервисов, а не
    SOCKS5/HTTP protoM.
- `core/tun_local_listeners_test.go`:
  - `TestModeTUNSkipsConfiguredLocalListenersAndModeLocalStillBinds` — прямой
    тест `core.Engine`: `ModeTUN` + `SkipLocalListeners` не привязывает
    заданные порты (в том числе уже занятые) и не слушает их; `ModeLocal`
    по-прежнему привязывает явные loopback `socks5`/`http`, отвечает на
    SOCKS5 greeting без auth и освобождает порты после `Stop`.

- `mobile/diagnostics_protection_test.go`:
  - `TestSocketProtectionPolicySkipsOnlyWhenNoVpnActive` — холостая диагностика до VPN не вызывает `ProtectFD`, смена состояния на активный VPN включает обязательную защиту, отказ `protect` и отсутствие моста завершаются ошибкой без fallback, возврат в idle снова разрешает диагностику.
  - `TestProbeAndDiagnoseBeforeVpnDoNotFailOnRejectedProtect` и
    `TestDiagnoseWithProgressColdStartAndActiveProtection` — холодный старт
    `mobile.Controller` без VPN (включая `DiagnoseWithProgress` с
    `ProgressListener`, то есть путь Android-gateway) не вызывает
    `VpnService.protect`; при активном VPN отказ `protect` даёт ошибку
    `VpnService.protect rejected outbound socket` без обхода защиты.
  - `TestDiagnoseCancelDuringConnectReturnsCancelledPromptly` — отмена
    прерывает диагностику; секреты редакциируются.
- `mobile/mtu_settings_test.go`, `internal/settings/mtu_test.go`:
  - значение по умолчанию 1500, границы 576/65535 принимаются,
    575/65536 отклоняются с закрытием fd; `SnapshotJSON` сообщает активный
    MTU; буфер чтения стека `max(MTU + 256, 65536)` покрывает максимальный
    IP-пакет, а `VpnService.Builder.setMtu` получает проверенное значение.
- `android/app/src/test/.../VpnHelpersTest.kt`: `VpnSocketProtectionPolicy`
  не вызывает `protect` без установленного интерфейса, а при активном
  интерфейсе/исключении возвращает отказ.
- `android/app/src/test/.../DiagnosticsStateRegressionTest.kt`: этапы,
  результат, ошибка отсутствующего сервиса и отмена без гонки статуса.

## Фоновая работа VPN и расход батареи

Это описание частоты фоновых опросов Android-клиента. Оно не является измерением
процентов батареи: без `batterystats` на устройстве сравниваются только число
JNI-вызовов, размер JSON и период таймеров.

- Пока VPN в `RUNNING`, сервис держит foreground-уведомление. Текст трафика
  обновляется раз в 1 с при включённом экране. При погашенном экране тикер
  не делает JNI-снимок и не вызывает `notify`; `SCREEN_ON` сразу перезапускает
  обновление. Повторный `notify` пропускается, если заголовок и текст не
  изменились. Если `SCREEN_OFF` не дошёл, запасной интервал проверки 15 с.
  Kill Switch по-прежнему показывает отдельное блокирующее уведомление без
  этого тикера.
- Семплер пропускной способности в `mobile.Controller` остаётся 1 Гц, чтобы
  график не рвался. UI на переднем плане запрашивает только окно выбранного
  периода (`GetTrafficHistoryWindowJSON`: 60/300/900/3600 с), а не все 3600
  точек каждую секунду.
- Тик `refreshSnapshot` идёт только пока Activity в `RESUMED`. `MainActivity`
  передаёт в контроллер фактический layout Обзора:
  `setOverviewSplitLayout(isExpandedWidth && wideSplitPanels)`. Пока отчёта нет,
  default остаётся `true`, чтобы планшетный split не устаревал. После
  `setOverviewSplitLayout(false)` скрытые панели не тянут историю трафика,
  список соединений и логи. Возврат на Обзор, смена вкладки/периода,
  полноэкранный монитор и смена split сразу обновляют снимок.
- Периодическую синхронизацию подписок выполняет Go scheduler контроллера
  (проверка раз в минуту). Второй Android `SubscriptionSyncWorker` в сервисе
  не запускается.
- `NotifyPowerResume` вызывается при выходе из Doze и при включении экрана
  только если экран был выключен не меньше 30 с. Короткое включение экрана
  больше не сбрасывает пулы сокетов. Смена физической сети по-прежнему
  обрабатывается отдельно с debounce 1.5 с.
- Wakelock в Android-клиенте не берётся. После остановки сессии тикер
  уведомления, power receiver и network callback снимаются.

UI не крутит циклическую полосу Connect, пока Activity ниже `RESUMED`, и не
перерисовывает скрытые панели мониторинга.

## Границы утверждений

- Неавторизованного локального SOCKS5/HTTP-listener в Android VPN нет,
  включая `127.0.0.1`, `::1` и `localhost`; следовательно, через него нельзя
  получить доступ к туннелю или узнать/использовать адрес входного сервера.
  Фиктивная авторизация не добавлялась.
- Это утверждение относится к доступу других приложений через локальный
  прокси. Оно не обещает сокрытия адреса сервера от самой ОС Android,
  VPN-фреймворка, root-пользователя или внешнего наблюдателя сети: ОС видит
  VPN-интерфейс и исходящие сокеты приложения. Локальный SOCKS5 здесь не
  участвует.
- Тесты мобильного моста выполняются на Linux-хосте через реальный
  файловый дескриптор и gVisor netstack, а не на живом Android-устройстве;
  путь `VpnService.Builder` и per-app правил проверяется по исходникам, а
  Go-часть, принимающая решение о listener, — исполняемыми тестами.
