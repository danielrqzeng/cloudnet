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

cat >"$DIR/endpoint-b.yaml" <<EOF
listen: ""
socket: "$DIR/ep-b.sock"
forwardNode: 2
forwardPort: 9000
proxyIngress: ""
EOF

cat >"$DIR/proxy-b.yaml" <<EOF
nodeID: 2
listen: "127.0.0.1:4434"
ingress: ""
endpointSocket: "$DIR/ep-b.sock"
cert: "$DIR/proxy-2.pem"
key: "$DIR/proxy-2-key.pem"
ca: "$DIR/ca.pem"
transport: quic
EOF

cat >"$DIR/proxy-a.yaml" <<EOF
nodeID: 1
listen: "127.0.0.1:4433"
peer: "127.0.0.1:4434"
ingress: "127.0.0.1:17000"
endpointSocket: "$DIR/ep-a.sock"
cert: "$DIR/proxy-1.pem"
key: "$DIR/proxy-1-key.pem"
ca: "$DIR/ca.pem"
transport: quic
EOF

cat >"$DIR/endpoint-a.yaml" <<EOF
listen: "127.0.0.1:18080"
forwardNode: 2
forwardPort: 9000
proxyIngress: "127.0.0.1:17000"
EOF

"$MGR" echo --listen 127.0.0.1:9000 >"$DIR/echo.log" 2>&1 &
PIDS+=($!)

"$ENDPOINT" -config "$DIR/endpoint-b.yaml" >"$DIR/ep-b.log" 2>&1 &
PIDS+=($!)

"$PROXY" -config "$DIR/proxy-b.yaml" >"$DIR/proxy-b.log" 2>&1 &
PIDS+=($!)

sleep 0.3
"$PROXY" -config "$DIR/proxy-a.yaml" >"$DIR/proxy-a.log" 2>&1 &
PIDS+=($!)

sleep 0.3
"$ENDPOINT" -config "$DIR/endpoint-a.yaml" >"$DIR/ep-a.log" 2>&1 &
PIDS+=($!)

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
