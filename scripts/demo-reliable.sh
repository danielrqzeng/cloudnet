#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export GOCACHE="${GOCACHE:-$ROOT/.gocache}"
export GOPATH="${GOPATH:-$ROOT/.gopath}"
export GOMODCACHE="${GOMODCACHE:-$ROOT/.gomodcache}"
MGR="$ROOT/bin/cloudnet-mgr"
PROXY="$ROOT/bin/cloudnet-proxy"
ENDPOINT="$ROOT/bin/cloudnet-endpoint"
DIR="${DIR:-/tmp/cloudnet-reliable}"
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

field() {
  awk -v key="$1" '$1 == key":" {print $2}'
}

ENDPOINT_KEYS="$("$MGR" session-key)"
EMBED_KEYS="$("$MGR" session-key)"
ENDPOINT_XPRIV="$(printf '%s\n' "$ENDPOINT_KEYS" | field private)"
ENDPOINT_XPUB="$(printf '%s\n' "$ENDPOINT_KEYS" | field public)"
ENDPOINT_SPRIV="$(printf '%s\n' "$ENDPOINT_KEYS" | field signing-private)"
ENDPOINT_SPUB="$(printf '%s\n' "$ENDPOINT_KEYS" | field signing-public)"
EMBED_SPRIV="$(printf '%s\n' "$EMBED_KEYS" | field signing-private)"
EMBED_SPUB="$(printf '%s\n' "$EMBED_KEYS" | field signing-public)"

cat >"$DIR/endpoint-b.yaml" <<EOF
listen: ""
socket: "$DIR/ep-b.sock"
forwardNode: 2
forwardPort: 9000
proxyIngress: ""
sessionPrivateKey: "$ENDPOINT_XPRIV"
sessionSigningKey: "$ENDPOINT_SPRIV"
embedPublicKey:
  - "$EMBED_SPUB"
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
(cd "$ROOT" && go build -o "$DIR/cloudnet-embed" ./examples/embed)
for _ in $(seq 1 30); do
  if "$DIR/cloudnet-embed" --proxy 127.0.0.1:17000 --node 2 --port 9000 \
    --endpoint-public-key "$ENDPOINT_XPUB" \
    --endpoint-signing-key "$ENDPOINT_SPUB" \
    --embed-signing-key "$EMBED_SPRIV" \
    --data hello; then
    exit 0
  fi
  sleep 0.2
done
exit 1
