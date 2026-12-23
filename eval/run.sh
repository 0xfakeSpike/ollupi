#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
subset=smoke
case ${1:-} in
"" | -*) ;;
*)
	subset=$1
	shift
	;;
esac
model=${MODEL:-deepseek/deepseek-flash}
tasks_dir=${TASKS_DIR:-$HOME/harbor-tasks/terminal-bench-2.0}
export PATH="$HOME/.local/bin:$PATH"

fail() {
	echo "eval/run.sh: $*" >&2
	exit 1
}

if [ "$subset" = probe ]; then
	tasks_dir=$root/eval/probe/build
	python3 "$root/eval/probe/tasks.py" "$tasks_dir"
	ARCHES=${ARCHES:-$(docker version -f '{{.Server.Arch}}')}
	export ARCHES
fi

command -v harbor >/dev/null || fail "harbor is not installed: uv tool install --python 3.12 harbor==0.25.0"
docker info >/dev/null 2>&1 || fail "Docker is not running"
[ -n "${OLLUPI_API_KEY:-}" ] || fail "set OLLUPI_API_KEY to the provider's key"

if [ "$subset" != probe ] && [ ! -d "$tasks_dir" ]; then
	echo "Downloading terminal-bench@2.0 into $tasks_dir"
	tmp=$(mktemp -d)
	harbor download terminal-bench@2.0 -o "$tmp"
	mkdir -p "$(dirname "$tasks_dir")"
	mv "$tmp/terminal-bench" "$tasks_dir"
	rmdir "$tmp"
fi

echo "Checking that containers reach the internet"
docker run --rm python:3.12-slim python -c '
import sys, urllib.request
for url in ("http://deb.debian.org/debian/dists/bookworm/main/binary-amd64/Packages.xz",
            "https://github.com/astral-sh/uv/releases/download/0.9.5/uv-x86_64-unknown-linux-gnu.tar.gz"):
    try:
        with urllib.request.urlopen(url, timeout=30) as r:
            r.read(1 << 20)  # a proxy that stalls on large downloads stalls well before 1 MB
    except Exception as e:
        sys.exit(f"{url}: {e}")
' || fail "a container could not download what verifiers need; see eval/README.md on networks behind a proxy"

named=
custom=
for arg in "$@"; do
	case $arg in
	-i | --include-task-name | --include-task-name=*) named=1 ;;
	--agent-timeout-multiplier | --agent-timeout-multiplier=* | --timeout-multiplier | --timeout-multiplier=* | \
	-c | -c?* | --config | --config=* | -m | --model | --model=* | -a | --agent | --agent=*) custom=1 ;;
	esac
done
if [ -n "$named" ] || [ "$subset" = all ] || [ "$subset" = probe ]; then
	includes=
else
	[ -f "$root/eval/subsets/$subset.txt" ] || fail "no subset eval/subsets/$subset.txt"
	includes=$(sed -e 's/#.*//' -e '/^[[:space:]]*$/d' -e 's/^/-i /' "$root/eval/subsets/$subset.txt")
fi

"$root/eval/build.sh" --if-stale

cd "$root"
concurrency=2
local_budget=
case $model in
local/*)
	[ "$subset" = probe ] || concurrency=1
	if [ "$subset" = smoke ] && [ -z "$custom" ]; then
		local_budget=1800
	fi
	;;
esac

# Harbor replaces configured agents when -a is present. Set the model and
# absolute limit together so tasks with different budgets all get 30 minutes.
if [ -n "$local_budget" ]; then
	config_dir=$(mktemp -d)
	trap 'unlink "$config_dir/agent.json"; rmdir "$config_dir"' EXIT
	python3 - "$model" "$local_budget" > "$config_dir/agent.json" <<'PY'
import json
import sys
agent = dict(name="ollupi_agent:Ollupi", model_name=sys.argv[1], override_timeout_sec=int(sys.argv[2]))
print(json.dumps({"agents": [agent]}))
PY
	set -- --config "$config_dir/agent.json" "$@"
	echo "Local development run with a ${local_budget}s agent limit" >&2
else
	set -- -m "$model" -a ollupi_agent:Ollupi "$@"
fi
# shellcheck disable=SC2086
PYTHONPATH="$root/eval/harbor${PYTHONPATH:+:$PYTHONPATH}" \
	harbor run -p "$tasks_dir" $includes -n "${N:-$concurrency}" --max-retries 1 \
	-o eval/jobs "$@"
python3 "$root/eval/report.py"
