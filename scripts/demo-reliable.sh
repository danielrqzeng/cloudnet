#!/usr/bin/env bash
# 进程内可靠会话冒烟测试；生产部署通过 etcd 发现。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export GOCACHE="${GOCACHE:-$ROOT/.gocache}"
cd "$ROOT"
go run ./scripts/demo-harness --reliable
