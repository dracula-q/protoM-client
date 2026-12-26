#!/bin/bash
# protoM end-to-end exercise: real processes, real sockets, real client.
# Needs Linux, Go, curl, openssl and python3. Uses loopback and a temporary directory.
set -uo pipefail

# Every curl in this test must pass through the configured SOCKS5 listener.
unset no_proxy NO_PROXY

ROOT=$(cd "$(dirname "$0")/.." && pwd) || exit 1
WORK=$(mktemp -d) || exit 1
(cd "$ROOT" && go build -mod=readonly -o "$WORK/" ./cmd/protom-client github.com/dracula-q/protoM/cmd/protom-server github.com/dracula-q/protoM/cmd/protom-relay) || {
  echo "FAIL: build"; rm -rf "$WORK"; exit 1
}
cd "$WORK" || exit 1

PORT_HTTP=18080
PORT_PROTO=18443
PORT_SOCKS=11080
PORT_SILENT=18081
PORT_UDP=18443
PORT_UDP_ECHO=18082
PORT_PROTO2=18444
PORT_RELAY=18445
PORT_SOCKS2=11081

cleanup() {
  [ -n "${SRV_PID:-}" ] && kill "$SRV_PID" 2>/dev/null
  [ -n "${CLI_PID:-}" ] && kill "$CLI_PID" 2>/dev/null
  [ -n "${HTTP_PID:-}" ] && kill "$HTTP_PID" 2>/dev/null
  [ -n "${SIL_PID:-}" ] && kill "$SIL_PID" 2>/dev/null
  for p in ${MORE_PIDS:-}; do kill "$p" 2>/dev/null; done
  wait 2>/dev/null
  cd /
  rm -rf "$WORK"
}
trap cleanup EXIT

# --- 1. HTTP backend with a 2 MiB random file -------------------------
dd if=/dev/urandom of=payload.bin bs=1M count=2 status=none
python3 -m http.server $PORT_HTTP --bind 127.0.0.1 >/dev/null 2>&1 &
HTTP_PID=$!

# A silent TCP target: accepts, never answers (for the idle-junk probe).
python3 - "$PORT_SILENT" <<'PY' >/dev/null 2>&1 &
import socket, sys, threading
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1]))); s.listen(8)
while True:
    c, _ = s.accept()
    threading.Thread(target=lambda cc: __import__('time').sleep(600) or cc.close(), args=(c,), daemon=True).start()
PY
SIL_PID=$!
sleep 0.5
WANT_SHA=$(sha256sum payload.bin | cut -d' ' -f1)

# --- 2. protoM server --------------------------------------------------
./protom-server -init >/dev/null || { echo "FAIL: server -init"; exit 1; }
cat > server.json <<EOF
{
  "listen": "127.0.0.1:$PORT_PROTO",
  "epoch": "e2e-test",
  "secret_file": "dialect.secret",
  "users_file": "users.json",
  "udp_listen": "127.0.0.1:$PORT_UDP",
  "allow_private": true,
  "idle_junk_sec": 2,
  "rotation": { "bytes": 65536, "streams": 0, "sec": 0 }
}
EOF
./protom-server -config server.json > server.log 2>&1 &
SRV_PID=$!
sleep 0.5
kill -0 $SRV_PID 2>/dev/null || { echo "FAIL: server did not start"; cat server.log; exit 1; }

LINK=$(./protom-server -config server.json -link 127.0.0.1:$PORT_PROTO)

# Exercise the signal handler with a malformed file, the last removal, and restoration.
cp users.json original-users.json
reload_users() {
  kill -HUP "$SRV_PID" || return 1
  for i in $(seq 50); do
    grep -Fq "$1" server.log && return 0
    sleep 0.1
  done
  cat server.log
  return 1
}
echo '{' > users.json
reload_users "users reload failed" || exit 1

# --- 3. protoM client (SOCKS5 entry) ------------------------------------
cat > client.json <<EOF
{
  "socks5": "127.0.0.1:$PORT_SOCKS",
  "links": ["$LINK"],
  "idle_reap_sec": 300,
  "idle_junk_sec": 2,
  "rotation": { "bytes": 65536, "streams": 0, "sec": 0 }
}
EOF
./protom-client -config client.json > client.log 2>&1 &
CLI_PID=$!
sleep 0.8
kill -0 $CLI_PID 2>/dev/null || { echo "FAIL: client did not start"; cat client.log; exit 1; }

echo "== small request through the tunnel =="
curl -s --max-time 20 --socks5 127.0.0.1:$PORT_SOCKS \
  http://127.0.0.1:$PORT_HTTP/server.json -o got_small.bin
SZ=$(stat -c%s got_small.bin)
echo "fetched $SZ bytes"
[ "$SZ" -ge 10 ] || { echo "FAIL: small fetch"; exit 1; }

echo '[]' > users.json
reload_users "reloaded 0 users" || exit 1
mv original-users.json users.json
reload_users "reloaded 1 users" || exit 1

server_accepts() {
  local prev
  prev=$(grep -c 'status: conns=' server.log 2>/dev/null || true)
  kill -USR1 "$SRV_PID" || return 1
  for _ in $(seq 50); do
    local cur
    cur=$(grep -c 'status: conns=' server.log 2>/dev/null || true)
    if [ "$cur" -gt "$prev" ]; then
      grep 'status: conns=' server.log | tail -n1 | sed -n 's/.*accepts=\([0-9]*\).*/\1/p'
      return 0
    fi
    sleep 0.05
  done
  return 1
}

echo "== 2 MiB download + verified TCP rotation (64 KiB cap) =="
ACC0=$(server_accepts) || { echo "FAIL: could not read server accepts"; exit 1; }
START=$(date +%s%N)
curl -s --max-time 120 --socks5 127.0.0.1:$PORT_SOCKS \
  http://127.0.0.1:$PORT_HTTP/payload.bin -o got.bin
END=$(date +%s%N)
GOT_SHA=$(sha256sum got.bin | cut -d' ' -f1)
SIZE=$(stat -c%s got.bin)
MS=$(( (END - START) / 1000000 ))
echo "downloaded $SIZE bytes in ${MS}ms ($(( 2 * 1024 * 1024 * 1000 / (MS + 1) / 1024 )) KiB/s effective)"
[ "$GOT_SHA" = "$WANT_SHA" ] || { echo "FAIL: sha mismatch"; exit 1; }
echo "sha256 OK"

# Live streams finish on their original connection; subsequent streams after the
# 64 KiB cap must open fresh TCP connections (rotation).
dd if=/dev/urandom of=rot.bin bs=1K count=128 status=none
ROT_SHA=$(sha256sum rot.bin | cut -d' ' -f1)
for i in 1 2 3; do
  curl -s --max-time 30 --socks5 127.0.0.1:$PORT_SOCKS \
    http://127.0.0.1:$PORT_HTTP/rot.bin -o rot_got.bin || { echo "FAIL: rotation fetch $i"; exit 1; }
  [ "$(sha256sum rot_got.bin | cut -d' ' -f1)" = "$ROT_SHA" ] || { echo "FAIL: rotation sha $i"; exit 1; }
done
ACC1=$(server_accepts) || { echo "FAIL: could not read server accepts"; exit 1; }
ROT_CONNS=$((ACC1 - ACC0))
echo "server accepts grew by $ROT_CONNS across 4 >64KiB transfers (before=$ACC0 after=$ACC1)"
[ "$ROT_CONNS" -ge 3 ] || { echo "FAIL: rotation did not open new connections"; exit 1; }

echo "== idle junk: silent target, measure exact tunnel TCP bytes for 6 s =="
PORT_COUNT=18449
PORT_SOCKS_IDLE=11088
python3 - "$PORT_COUNT" "$PORT_PROTO" <<'PY' >/dev/null 2>&1 &
import os, socket, sys, threading
listen_port, target_port = int(sys.argv[1]), int(sys.argv[2])
lock = threading.Lock()
counts = [0, 0]
def flush():
    tmp = "idle_counts.txt.tmp"
    with open(tmp, "w") as f:
        f.write(f"{counts[0]} {counts[1]}\n")
    os.replace(tmp, "idle_counts.txt")
flush()
def pipe(src, dst, idx):
    try:
        while True:
            data = src.recv(16384)
            if not data:
                break
            with lock:
                counts[idx] += len(data)
                flush()
            dst.sendall(data)
    except OSError:
        pass
    finally:
        try: dst.shutdown(socket.SHUT_WR)
        except OSError: pass
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", listen_port)); s.listen(8)
while True:
    c, _ = s.accept()
    u = socket.create_connection(("127.0.0.1", target_port))
    threading.Thread(target=pipe, args=(c, u, 0), daemon=True).start()
    threading.Thread(target=pipe, args=(u, c, 1), daemon=True).start()
PY
MORE_PIDS="${MORE_PIDS:-} $!"
sleep 0.3
IDLE_LINK=$(echo "$LINK" | sed "s/127.0.0.1:$PORT_PROTO/127.0.0.1:$PORT_COUNT/")
cat > client_idle.json <<EOF
{
  "socks5": "127.0.0.1:$PORT_SOCKS_IDLE",
  "links": ["$IDLE_LINK"],
  "idle_reap_sec": 300,
  "idle_junk_sec": 2
}
EOF
./protom-client -config client_idle.json > client_idle.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.4
# Hold one tunnel connection fully idle via the silent target.
curl -s --max-time 9 --socks5 127.0.0.1:$PORT_SOCKS_IDLE \
  http://127.0.0.1:$PORT_SILENT/ -o /dev/null &
HOLD_PID=$!
MORE_PIDS="$MORE_PIDS $HOLD_PID"
sleep 1
read -r C2S0 S2C0 < idle_counts.txt
sleep 6
read -r C2S1 S2C1 < idle_counts.txt
kill $HOLD_PID 2>/dev/null
DC2S=$((C2S1 - C2S0))
DS2C=$((S2C1 - S2C0))
echo "exact tunnel idle bytes over 6 s: c2s=$DC2S s2c=$DS2C"
[ "$DC2S" -gt 50 ] && [ "$DS2C" -gt 50 ] || { echo "FAIL: no bidirectional idle junk observed (c2s=$DC2S s2c=$DS2C)"; exit 1; }

echo "== post-idle request =="
curl -s --max-time 20 --socks5 127.0.0.1:$PORT_SOCKS \
  http://127.0.0.1:$PORT_HTTP/server.json -o post.bin
SZ=$(stat -c%s post.bin)
echo "post-idle fetch: $SZ bytes"
[ "$SZ" -ge 10 ] || { echo "FAIL: dead after idle"; exit 1; }

echo "== concurrent browser-like load (6 parallel fetches) =="
PIDS=""
for i in 1 2 3 4 5 6; do
  curl -s --max-time 60 --socks5 127.0.0.1:$PORT_SOCKS \
    http://127.0.0.1:$PORT_HTTP/payload.bin -o par_$i.bin &
  PIDS="$PIDS $!"
done
for pid in $PIDS; do wait "$pid" || { echo "FAIL: parallel curl"; exit 1; }; done
for i in 1 2 3 4 5 6; do
  S=$(sha256sum par_$i.bin | cut -d' ' -f1)
  [ "$S" = "$WANT_SHA" ] || { echo "FAIL: parallel fetch $i corrupted"; exit 1; }
done
echo "all 6 parallel 2 MiB fetches intact"

echo "== stranger probe: 256 KiB of garbage gets silence, no close =="
python3 - "$PORT_PROTO" <<'PY'
import os, socket, sys
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])))
s.sendall(os.urandom(256 * 1024))
s.settimeout(3)
try:
    data = s.recv(64)
except socket.timeout:
    print("silent and open after 3 s")
    sys.exit(0)
print("FAIL: server reacted:", repr(data))
sys.exit(1)
PY
[ $? -eq 0 ] || exit 1

echo "== HTTPS through SOCKS5: the ClientHello rides with the stream's open =="
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout tls.key -out tls.crt \
  -days 1 -subj /CN=localhost -addext subjectAltName=DNS:localhost >/dev/null 2>&1 || { echo "FAIL: openssl"; exit 1; }
python3 - 18083 <<'PY' >/dev/null 2>&1 &
import http.server, ssl, sys
srv = http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), http.server.SimpleHTTPRequestHandler)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); ctx.load_cert_chain("tls.crt", "tls.key")
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
srv.serve_forever()
PY
MORE_PIDS="${MORE_PIDS:-} $!"
sleep 0.5
for i in 1 2 3 4 5; do
  curl -s --max-time 15 --cacert tls.crt --socks5-hostname 127.0.0.1:$PORT_SOCKS https://localhost:18083/payload.bin -o tls.bin || exit 1
  [ "$(sha256sum tls.bin | cut -d' ' -f1)" = "$WANT_SHA" ] || { echo "FAIL: HTTPS fetch $i"; cat client.log; exit 1; }
done
echo "5 HTTPS fetches intact"
# A refused HTTPS target: success was reported early, so curl sees the
# connection close instead of a SOCKS error, and must not hang.
if curl --noproxy '' -s --max-time 10 --cacert tls.crt --socks5-hostname 127.0.0.1:$PORT_SOCKS https://localhost:18099/ -o /dev/null; then
  echo "FAIL: a refused HTTPS target answered"; exit 1
fi
grep -q 'SOCKS5 CONNECT: connection refused$' client.log || { echo "FAIL: missing refusal in client log"; exit 1; }
echo "refused HTTPS target closes promptly and logs the reason"

echo "== UDP through SOCKS5, with a real UDP port on the server =="
python3 - "$PORT_UDP_ECHO" <<'PY' >/dev/null 2>&1 &
import socket, sys
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind(("127.0.0.1", int(sys.argv[1])))
while True:
    d, a = s.recvfrom(65535)
    s.sendto(d, a)
PY
MORE_PIDS="$MORE_PIDS $!"
sleep 0.3
cat > udp_client.py <<'PY'
import socket, struct, sys, os
socks_port, echo_port = int(sys.argv[1]), int(sys.argv[2])
c = socket.create_connection(("127.0.0.1", socks_port))
c.sendall(b"\x05\x01\x00"); assert c.recv(2) == b"\x05\x00"
c.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")
r = c.recv(10); assert r[1] == 0, "associate refused"
relay = (socket.inet_ntoa(r[4:8]), struct.unpack(">H", r[8:10])[0])
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.settimeout(5)
head = b"\x00\x00\x00\x01" + socket.inet_aton("127.0.0.1") + struct.pack(">H", echo_port)
for i in range(50):
    body = os.urandom(20 + i * 20)
    u.sendto(head + body, relay)
    d, _ = u.recvfrom(65535)
    assert d == head + body, "datagram %d corrupted" % i
print("50 datagrams echoed intact")
PY
python3 udp_client.py $PORT_SOCKS $PORT_UDP_ECHO || { echo "FAIL: UDP through SOCKS5"; exit 1; }

echo "== links, two servers, one behind a relay, with the shield, with automatic epochs =="
sed -e "s/$PORT_PROTO/$PORT_PROTO2/" -e 's/e2e-test/e2e-second/' server.json \
  | python3 -c "import json,sys; c=json.load(sys.stdin); c.pop('udp_listen'); c['replay_file']='replay2.cache'; c['opening_shield']=True; c['epoch_days']=30; print(json.dumps(c))" > server2.json
./protom-server -config server2.json > server2.log 2>&1 &
SRV2_PID=$!
MORE_PIDS="$MORE_PIDS $SRV2_PID"
./protom-relay -listen 127.0.0.1:$PORT_RELAY -to 127.0.0.1:$PORT_PROTO2 > relay.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.5
LINK1=$(./protom-server -config server.json -link 127.0.0.1 -name one)
LINK2=$(./protom-server -config server2.json -link 127.0.0.1 -name two)
# Give the relay link an unreachable exit address so a direct dial cannot pass.
RELAY_LINK=$(./protom-server -config server2.json -link 127.0.0.2)
python3 - "$LINK1" "$RELAY_LINK" "$PORT_RELAY" "$PORT_SOCKS2" > client2.json <<'PYCODE'
import json, sys
one, two, relay, socks = sys.argv[1:]
print(json.dumps({"socks5": "127.0.0.1:" + socks, "balance": {"mode": "random"},
                  "links": [one, two + "&via=127.0.0.1:" + relay + "#two"]}))
PYCODE
./protom-client -config client2.json > client2.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.5
for i in 1 2 3 4 5 6 7 8 9 10; do
  curl -s --max-time 20 --socks5 127.0.0.1:$PORT_SOCKS2 http://127.0.0.1:$PORT_HTTP/payload.bin -o bal.bin || exit 1
  [ "$(sha256sum bal.bin | cut -d' ' -f1)" = "$WANT_SHA" ] || { echo "FAIL: fetch $i through balanced client"; cat client2.log; exit 1; }
done
echo "== path check from a real client =="
./protom-client -config client2.json -check > check.log 2>&1 || { echo "FAIL: -check"; cat check.log; exit 1; }
grep -qE 'download 16\.0 MiB: ok' check.log || { echo "FAIL: -check report"; cat check.log; exit 1; }
[ "$(grep -c '^connect: ok' check.log)" = 2 ] || { echo "FAIL: -check did not reach both servers"; cat check.log; exit 1; }
grep -E '^(==|connect|udp)' check.log
[ -s replay2.cache ] || { echo "FAIL: nothing reached the second server through the relay"; exit 1; }

echo "== exit policy and port range: a server on 18446-18448 without allow_private =="
python3 -c "import json; c=json.load(open('server.json')); c.update(listen='127.0.0.1:18446-18448', replay_file='replay3.cache', allow_private=False); c.pop('udp_listen'); print(json.dumps(c))" > server3.json
./protom-server -config server3.json > server3.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.5
LINK3=$(./protom-server -config server3.json -link 127.0.0.1)
case "$LINK3" in *ports=18446-18448*) ;; *) echo "FAIL: the link has no port range"; exit 1 ;; esac
python3 -c "import json,sys; print(json.dumps({'socks5':'127.0.0.1:11082','links':[sys.argv[1]]}))" "$LINK3" > client3.json
./protom-client -config client3.json > client3.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.5
if curl -s --max-time 10 --socks5 127.0.0.1:11082 http://127.0.0.1:$PORT_HTTP/server.json -o /dev/null; then
  echo "FAIL: reached the server's loopback through the exit"; exit 1
fi
echo "refused"

echo "== modes: single, single without failover, pins =="
python3 - "$LINK1" "$LINK2" > client4.json <<'PY'
import json, sys
one, two = sys.argv[1:]
print(json.dumps({"socks5": "127.0.0.1:11084", "links": [two, one],
                  "balance": {"mode": "single", "failover": False}}))
PY
python3 - "$LINK1" "$LINK2" > client5.json <<'PY'
import json, sys
one, two = sys.argv[1:]
print(json.dumps({"socks5": "127.0.0.1:11085", "links": [two, one], "balance": {"mode": "single"}}))
PY
python3 - "$LINK1" "$LINK2" > client6.json <<'PY'
import json, sys
one, two = sys.argv[1:]
print(json.dumps({"socks5": "127.0.0.1:11086", "links": [one, two],
                  "balance": {"mode": "random", "pin": {"localhost": "two"}}}))
PY
for n in 4 5 6; do ./protom-client -config client$n.json > client$n.log 2>&1 & MORE_PIDS="$MORE_PIDS $!"; done
sleep 0.6
fetch() { curl -s --max-time 15 --socks5-hostname 127.0.0.1:$1 http://$2:$PORT_HTTP/server.json -o /dev/null; }
fetch 11084 127.0.0.1 || { echo "FAIL: single mode while its server is up"; exit 1; }
fetch 11086 localhost || { echo "FAIL: pinned site while its server is up"; exit 1; }
echo "single and pinned fetches work while the server is up"

# A UDP session that must outlive its server: it starts on the second server
# (first in single mode) and keeps pinging across the stop.
cat > udp_session.py <<'PY'
import socket, struct, sys, os, time
socks_port, echo_port = int(sys.argv[1]), int(sys.argv[2])
c = socket.create_connection(("127.0.0.1", socks_port))
c.sendall(b"\x05\x01\x00"); assert c.recv(2) == b"\x05\x00"
c.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")
r = c.recv(10); assert r[1] == 0, "associate refused"
relay = (socket.inet_ntoa(r[4:8]), struct.unpack(">H", r[8:10])[0])
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.settimeout(0.2)
head = b"\x00\x00\x00\x01" + socket.inet_aton("127.0.0.1") + struct.pack(">H", echo_port)
killed_at = None
end = time.time() + 60
while time.time() < end:
    u.sendto(head + b"ping", relay)
    try:
        u.recvfrom(65535)
        if killed_at is None:
            open("udp_up", "w").close()
        else:
            print("UDP replies resumed %.1f s after the server stopped" % (time.time() - killed_at))
            sys.exit(0)
    except socket.timeout:
        pass
    if killed_at is None and os.path.exists("udp_killed"):
        killed_at = time.time()
    time.sleep(0.2)
print("UDP never resumed after the server stopped"); sys.exit(1)
PY
python3 udp_session.py 11085 $PORT_UDP_ECHO > udp_session.log 2>&1 &
UDP_SESSION=$!
MORE_PIDS="$MORE_PIDS $UDP_SESSION"
for i in $(seq 50); do [ -e udp_up ] && break; sleep 0.1; done
[ -e udp_up ] || { echo "FAIL: UDP session did not start"; cat udp_session.log; exit 1; }

echo "== failover: stop the second server, traffic moves =="
kill $SRV2_PID 2>/dev/null
wait $SRV2_PID 2>/dev/null
touch udp_killed
fetch 11084 127.0.0.1 && { echo "FAIL: single mode without failover moved to another server"; exit 1; }
fetch 11085 127.0.0.1 || { echo "FAIL: single mode with failover did not move on"; exit 1; }
fetch 11086 localhost && { echo "FAIL: a pinned site moved to another server"; exit 1; }
fetch 11086 127.0.0.1 || { echo "FAIL: an unpinned site did not move on"; exit 1; }
echo "single without failover and the pinned site fail; failover and unpinned sites move on"
for i in 1 2 3 4 5 6; do
  curl -s --max-time 30 --socks5 127.0.0.1:$PORT_SOCKS2 http://127.0.0.1:$PORT_HTTP/payload.bin -o bal.bin || exit 1
  [ "$(sha256sum bal.bin | cut -d' ' -f1)" = "$WANT_SHA" ] || { echo "FAIL: fetch $i after failover"; cat client2.log; exit 1; }
done
echo "6 fetches intact after the server stopped"
wait $UDP_SESSION || { echo "FAIL: UDP did not move to the other server"; cat udp_session.log; cat client5.log; exit 1; }
cat udp_session.log

echo "== a silent server does not hold streams up =="
# The first server accepts and never answers, like a blackholed one.
SILENT_LINK=$(echo "$LINK1" | sed "s/127.0.0.1:$PORT_PROTO/127.0.0.1:$PORT_SILENT/")
[ "$SILENT_LINK" != "$LINK1" ] || { echo "FAIL: could not point a link at the silent port"; exit 1; }
python3 -c "import json,sys; print(json.dumps({'socks5':'127.0.0.1:11087','links':[sys.argv[1], sys.argv[2]],'balance':{'mode':'single'}}))" "$SILENT_LINK" "$LINK1" > client7.json
./protom-client -config client7.json > client7.log 2>&1 &
MORE_PIDS="$MORE_PIDS $!"
sleep 0.5
for n in 1 2; do
  T0=$(date +%s%N)
  fetch 11087 127.0.0.1 || { echo "FAIL: fetch $n past a silent server"; cat client7.log; exit 1; }
  MS=$(( ($(date +%s%N) - T0) / 1000000 ))
  echo "fetch $n: ${MS} ms"
  [ $n = 1 ] && [ $MS -gt 6000 ] && { echo "FAIL: the first fetch waited for the silent server"; exit 1; }
  [ $n = 2 ] && [ $MS -gt 1500 ] && { echo "FAIL: the second fetch tried the silent server again"; exit 1; }
done

echo "== replay cache persisted =="
[ -s replay.cache ] || { echo "FAIL: replay.cache missing or empty"; exit 1; }
echo "replay.cache: $(stat -c%s replay.cache) bytes"

echo "== processes still healthy =="
kill -0 "$SRV_PID" && kill -0 "$CLI_PID" || { echo "FAIL: server or client exited"; exit 1; }

echo ""
echo "E2E: ALL CHECKS PASSED"
