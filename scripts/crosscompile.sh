#!/bin/sh
# Cross-compiles every package, tests included, for Windows and macOS: Docker runs Linux only, so the
# development gate checks here that the platform-specific files build. Run from sdk-go/:
#   docker compose run --rm dev sh scripts/crosscompile.sh
set -eu

for target in windows/amd64 darwin/arm64; do
	GOOS=${target%/*}
	GOARCH=${target#*/}
	export GOOS GOARCH
	echo "== $target: go vet"
	go vet ./...
	for pkg in $(go list ./...); do
		echo "== $target: go test -c $pkg"
		go test -c -o /dev/null "$pkg"
	done
done
echo "cross-compile ok"
