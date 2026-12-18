#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
version=$(git -C "$root" describe --tags --always --dirty)
if [ -n "$(git -C "$root" ls-files --others --exclude-standard)" ]; then
	version="${version%-dirty}-dirty"
fi
case $version in
*-dirty)
	changes=$( (git -C "$root" diff HEAD; git -C "$root" ls-files --others --exclude-standard -z | (cd "$root" && xargs -0 cat 2>/dev/null)) | shasum | cut -c1-8)
	version="$version+$changes"
	;;
esac
runner=${OLLUPI_SANDBOX_LINUX_SRC:-$root/../ollupi-sandbox-linux}
if [ ! -f "$runner/go.mod" ] && [ -z "${OLLUPI_SANDBOX_LINUX_SRC:-}" ]; then
	runner=$root/../../ollupi/ollupi-sandbox-linux
fi
if [ ! -f "$runner/go.mod" ]; then
	echo "set OLLUPI_SANDBOX_LINUX_SRC to the ollupi-sandbox-linux checkout" >&2
	exit 1
fi
profile=${OLLUPI_EVAL_PROFILE:-strict}
case "$profile" in
 strict) tags= ;;
 container) tags=harbor ;;
 *) echo "unknown OLLUPI_EVAL_PROFILE: $profile" >&2; exit 1 ;;
esac
arches=${ARCHES:-amd64}
mkdir -p "$root/eval/build"
# Docker needs a container-reachable proxy, not a host loopback address.
build_container() {
	if [ -n "${OLLUPI_BUILD_PROXY:-}" ]; then
		http_proxy="$OLLUPI_BUILD_PROXY" https_proxy="$OLLUPI_BUILD_PROXY" docker run --rm -e http_proxy -e https_proxy "$@"
	else
		docker run --rm "$@"
	fi
}
for arch in $arches; do
	case $arch in amd64|arm64) ;; *) echo "unsupported arch $arch" >&2; exit 1 ;; esac
	# Go caches this build independently of the engine revision.
	(cd "$runner" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags "$tags" -trimpath -ldflags="-s -w" -o "$root/eval/build/ollupi-sandbox-linux-$arch" .)
	stamp=$root/eval/build/STAMP-$arch
	if [ "${1:-}" = "--if-stale" ] && [ -x "$root/eval/build/ollupi-eval-linux-$arch" ] && [ "$(cat "$stamp" 2>/dev/null)" = "$version" ]; then
		echo "eval/build/ollupi-eval-linux-$arch is up to date ($version)"
	else
		# Reuse downloaded modules read-only. Go still verifies them against go.sum.
		build_container --platform "linux/$arch" -v "$root:/src" -v ollupi-eval-gocache:/go \
			-v "$(go env GOMODCACHE)/cache/download:/go-proxy:ro" \
			-e GOPROXY=file:///go-proxy,https://proxy.golang.org,direct -w /src golang:1.26-alpine sh -c "
			apk add --no-cache build-base >/dev/null &&
			CGO_ENABLED=1 go build -buildvcs=false -tags sqlite_fts5 \
				-ldflags '-s -w -linkmode external -extldflags -static -X main.version=$version' \
				-o eval/build/ollupi-eval-linux-$arch ./eval"
		echo "$version" > "$stamp"
		echo "eval/build/ollupi-eval-linux-$arch ($version)"
	fi
	python3 "$root/eval/harbor/runner_build.py" "$root" "$runner" "$arch" "$profile" "$version"
done
