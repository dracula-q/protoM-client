# Android VPN и локальный SOCKS5

Документ фиксирует фактический путь Android VPN в текущем клиенте и границы
проверенных утверждений. Он не описывает desktop-режим как изменённый: `Local`
и `System Proxy` продолжают работать самостоятельно.

## Фактический путь запуска

1. `MainActivity` по действию пользователя запускает `ProtomVpnService` с
   `ACTION_START` и `EXTRA_PROFILE_ID` (переключение профиля делает
   `reconnectVpnSession`: остановка текущей сессии, затем новый `ACTION_START`
   с идентификатором выбранного профиля).
2. `ProtomVpnService.startVpnSession(profileId)` строит TUN через
   `VpnService.Builder`: IPv4 `198.18.0.1/30`, маршруты `0.0.0.0/0` и `::/0`,
   DNS `198.18.0.2`, MTU 1500, правила per-app split tunneling
   (`SplitTunnelBuilderHelper`). Полученный дескриптор передаётся в
   `mobile.Controller.startVPN(profileId, fd, 1500, "198.18.0.1/30",
   "198.18.0.2", "block")`.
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
