#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
name=Qwen3-Embedding-0.6B-Q8_0
model=${1:-"$HOME/Models/Qwen3-Embedding-0.6B-GGUF/$name.gguf"}
[[ -r "$model" ]] || { echo "Missing model: $model" >&2; exit 1; }
work=$(mktemp -d)
pid=
cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
go build -tags sqlite_fts5 -o "$work/demo" ./examples/memory
port=$((20000 + RANDOM))
llama-server -m "$model" -a "$name" --embedding --pooling last -c 4096 -np 1 --host 127.0.0.1 --port "$port" >"$work/server.log" 2>&1 &
pid=$!
base="http://127.0.0.1:$port"
for i in {1..100}; do
  kill -0 "$pid" 2>/dev/null || break
  if curl --noproxy '*' --max-time 1 -fs "$base/health" >/dev/null; then
    OLLUPI_MEMORY_EMBEDDING_URL="$base/v1/embeddings" "$work/demo"
    exit 0
  fi
  sleep 0.2
done
tail -25 "$work/server.log" >&2
exit 1
