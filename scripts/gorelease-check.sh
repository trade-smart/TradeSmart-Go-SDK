#!/bin/sh
# The API compatibility gate of a release: gorelease's report of this module against the previous release tag.
# gorelease reports any change of an exported constant's value as an incompatible change, and every release changes
# one: Version (the SDK's version, which the User-Agent carries). So gorelease's own -version check refuses every
# release after the first. This script runs gorelease without -version and passes only when
#   - the report covers this module (a gorelease that could not load the base or the module fails here),
#   - every section is a list of compatible or incompatible changes (any other section or heading fails),
#   - the only incompatible change is, in the module's root package, exactly
#     Version: value changed from "<base without v>" to "<version without v>",
#   - the version is newer than the base, in the same major version, and a new minor version when there are
#     compatible changes (added API).
# Any other incompatible change fails, so a real break still stops the release. The first release has no base:
# then it runs gorelease -base=none -version=<version> as before.
# Run from the module folder (the root of the public repository; in the monorepo, a copy of sdk-go/ outside the
# checkout, since gorelease refuses a module in a subfolder whose path does not end in that folder's name):
#   docker compose run --rm deps sh scripts/gorelease-check.sh v2.2.0 v2.3.0
# A third argument names a saved gorelease report to check instead of running gorelease (the tests use it).
set -eu

module=github.com/trade-smart/TradeSmart-Go-SDK/v2
base=${1:-}
version=${2:-}
report_file=${3:-}

usage() {
	printf 'gorelease check: usage: sh scripts/gorelease-check.sh <base tag vX.Y.Z or none> <version vX.Y.Z> [report]\n' >&2
	printf 'gorelease check: %s\n' "$1" >&2
	exit 1
}
semver='v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}'
printf '%s\n' "$version" | grep -Eqx "$semver" || usage "the version \"$version\" is not vX.Y.Z"
if [ "$base" = none ]; then
	[ -z "$report_file" ] || usage "a saved report needs a base tag"
	exec gorelease -base=none -version="$version"
fi
printf '%s\n' "$base" | grep -Eqx "$semver" || usage "the base \"$base\" is not vX.Y.Z or none"

# The version numbers.
num() { printf '%s' "$1" | sed 's/^v//' | cut -d. -f"$2"; }
bmaj=$(num "$base" 1) bmin=$(num "$base" 2) bpat=$(num "$base" 3)
vmaj=$(num "$version" 1) vmin=$(num "$version" 2) vpat=$(num "$version" 3)
if [ "$vmaj" -ne "$bmaj" ]; then
	printf 'gorelease check FAILED: %s is a new major version of %s (a new module path, not this gate)\n' "$version" "$base" >&2
	exit 1
fi
if [ "$vmin" -lt "$bmin" ] || { [ "$vmin" -eq "$bmin" ] && [ "$vpat" -le "$bpat" ]; }; then
	printf 'gorelease check FAILED: %s is not newer than %s\n' "$version" "$base" >&2
	exit 1
fi

# The report.
if [ -n "$report_file" ]; then
	report=$(cat "$report_file")
else
	# gorelease exits non-zero when it finds incompatible changes; the report decides here.
	report=$(gorelease -base="$base" 2>&1) || true
fi
printf '%s\n' "$report"
printf '\n'

allowed="Version: value changed from \"${bmaj}.${bmin}.${bpat}\" to \"${vmaj}.${vmin}.${vpat}\""
# One line per finding: "problem <text>", "compatible", "root" (the module's own report was seen).
findings=$(printf '%s\n' "$report" | awk -v module="$module" -v allowed="$allowed" '
	/^# / {
		heading = substr($0, 3)
		section = ""
		if (heading == "summary") { pkg = ""; insummary = 1; next }
		insummary = 0
		if (heading == module) { pkg = "root"; print "root"; next }
		if (index(heading, module "/") == 1) { pkg = "sub"; next }
		print "problem unexpected heading: " $0
		pkg = ""
		next
	}
	insummary { next }
	/^## / {
		section = substr($0, 4)
		if (section != "incompatible changes" && section != "compatible changes") {
			print "problem unexpected section: " $0
		}
		next
	}
	/^[[:space:]]*$/ { next }
	{
		if (section == "compatible changes") { print "compatible"; next }
		if (section == "incompatible changes") {
			if (pkg == "root" && $0 == allowed && !seen++) { next }
			print "problem incompatible change: " $0
			next
		}
		print "problem line outside a section: " $0
	}
')

problems=0
fail() {
	printf 'gorelease check: %s\n' "$1" >&2
	problems=$((problems + 1))
}
if ! printf '%s\n' "$findings" | grep -qx root; then
	fail "no report for $module (gorelease could not compare the module with $base?)"
fi
printf '%s\n' "$findings" | sed -n 's/^problem //p' | while IFS= read -r line; do
	printf 'gorelease check: %s\n' "$line" >&2
done
count=$(printf '%s\n' "$findings" | grep -c '^problem ' || true)
problems=$((problems + count))
if printf '%s\n' "$findings" | grep -qx compatible && [ "$vmin" -eq "$bmin" ]; then
	fail "the report lists added API, which needs a new minor version, not $version"
fi
if [ "$problems" -ne 0 ]; then
	printf 'gorelease check FAILED: %s against %s (%s problems); the only incompatible change allowed is: %s\n' \
		"$version" "$base" "$problems" "$allowed" >&2
	exit 1
fi
printf 'gorelease check ok: %s against %s\n' "$version" "$base"
