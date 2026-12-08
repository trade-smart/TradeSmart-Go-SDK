#!/bin/sh
# Runs the Greeks and analytics packages' tests and the root package's conformance and derived-method tests
# compiled for linux/arm64. On arm64 the Go compiler fuses a multiply and an add into one FMA instruction
# (the Go spec allows it), while amd64 never does; the Greeks' boundary decisions (a price at the discounted
# intrinsic value, the 1e-8 price tolerance at large magnitudes) depend on separately rounded products, as in
# the Python reference, so a fused product flips pinned vectors. This gate catches such a change before the
# macOS (arm64) CI job does.
#
# The binaries are built for linux/arm64 (no cgo) and run here: natively on an arm64 host, or under the arm64
# emulation Docker Desktop registers (Windows and macOS hosts; on a Linux host register it, e.g. with
# qemu-user-static). Without either the gate fails and says so; it is never skipped. Run from the module root:
#   docker compose run --rm dev sh scripts/arm64greeks.sh
set -eu

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT

export GOOS=linux GOARCH=arm64 CGO_ENABLED=0
echo "== linux/arm64: go test -c (greeks, analytics, root)"
go test -c -o "$dir/greeks.test" ./greeks
go test -c -o "$dir/analytics.test" ./analytics
go test -c -o "$dir/root.test" .

if ! "$dir/greeks.test" -test.run '^$' > /dev/null 2>&1; then
	echo "arm64 gate: this host cannot run linux/arm64 binaries (no arm64 host and no arm64 emulation registered)" >&2
	exit 1
fi

# Each test binary runs in its package's folder, as go test runs it.
echo "== linux/arm64: greeks"
(cd greeks && "$dir/greeks.test" -test.count=1)
echo "== linux/arm64: analytics"
(cd analytics && "$dir/analytics.test" -test.count=1)
echo "== linux/arm64: root conformance and derived methods"
"$dir/root.test" -test.count=1 -test.run 'TestConformance|TestDerived'
echo "arm64 greeks ok"
