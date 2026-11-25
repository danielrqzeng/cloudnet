#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MGR="$ROOT/bin/cloudnet-mgr"
PROXY="$ROOT/bin/cloudnet-proxy"
ENDPOINT="$ROOT/bin/cloudnet-endpoint"
DIR="${DIR:-/tmp/cloudnet-demo}"
PIDS=()

cleanup() {
  for p in "${PIDS[@]:-}"; do
    kill "$p" 2>/dev/null || true
  done
}
trap cleanup EXIT

make -C "$ROOT" build >/dev/null

rm -rf "$DIR"
mkdir -p "$DIR"
"$MGR" pki --dir "$DIR" --nodes proxy-1,proxy-2 >/dev/null

"$MGR" echo --listen 127.0.0.1:9000 >"$DIR/echo.log" 2>&1 &
PIDS+=($!)

"$ENDPOINT" --listen "" --socket "$DIR/ep-b.sock" >"$DIR/ep-b.log" 2>&1 &
PIDS+=($!)

"$PROXY" --node-id 2 --listen 127.0.0.1:4434 --ingress "" \
  --endpoint-socket "$DIR/ep-b.sock" \
  --cert "$DIR/proxy-2.pem" --key "$DIR/proxy-2-key.pem" --ca "$DIR/ca.pem" \
  >"$DIR/proxy-b.log" 2>&1 &
PIDS+=($!)

sleep 0.5

"$PROXY" --node-id 1 --listen 127.0.0.1:4433 --peer 127.0.0.1:4434 \
  --ingress 127.0.0.1:17000 --endpoint-socket "$DIR/ep-a.sock" \
  --cert "$DIR/proxy-1.pem" --key "$DIR/proxy-1-key.pem" --ca "$DIR/ca.pem" \
  >"$DIR/proxy-a.log" 2>&1 &
PIDS+=($!)

sleep 0.5

"$ENDPOINT" --listen 127.0.0.1:18080 --forward-node 2 --forward-port 9000 \
  --proxy-ingress 127.0.0.1:17000 >"$DIR/ep-a.log" 2>&1 &
PIDS+=($!)

sleep 0.5

python3 - <<'PY'
import socket, sys, time
for _ in range(30):
    try:
        s = socket.create_connection(("127.0.0.1", 18080), timeout=1)
        s.sendall(b"hello\n")
        data = s.recv(1024)
        s.close()
        if data:
            print(data.decode(), end="")
            break
    except OSError:
        time.sleep(0.2)
else:
    sys.exit("demo: endpoint not ready")
PY
