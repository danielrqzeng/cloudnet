#!/usr/bin/env bash
# 进程内数据面冒烟测试；生产部署通过 etcd 发现，不使用静态 peer/ingress。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export GOCACHE="${GOCACHE:-$ROOT/.gocache}"
cd "$ROOT"
go run ./scripts/demo-harness
