#!/bin/sh
# Refuses to release a version whose text is not ready. A Go release is the tag, and the module zip of a version
# (README and CHANGELOG included, as pkg.go.dev shows them) is fixed forever once the module proxy has it, so this
# runs before the tag (release run book, step 1) and again first in the release workflow's tag job. It passes only
# when
#   - version.go declares const Version = "<version>",
#   - CHANGELOG.md has the heading "## [<version>] — YYYY-MM-DD" (dated, not "unreleased"),
#   - README.md says "unreleased" nowhere;
# otherwise it names each file and line that is not ready and exits 1. Run from the module folder (sdk-go/ in the
# monorepo, the root of the public repository):
#   docker compose run --rm dev sh scripts/releasecheck.sh 2.2.0
set -eu

version=${1:-}
if ! printf '%s\n' "$version" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+'; then
	printf 'release check: usage: sh scripts/releasecheck.sh X.Y.Z (the version without the v, not "%s")\n' "$version" >&2
	exit 1
fi
# The version as a pattern: its dots match only dots.
pattern=$(printf '%s' "$version" | sed 's/\./\\./g')
problems=0

problem() {
	# (printf, not echo: the message quotes file text, and dash's echo expands backslash escapes in it)
	printf 'release check: %s\n' "$1" >&2
	problems=$((problems + 1))
}

# version.go: the constant the User-Agent carries.
if [ ! -f version.go ]; then
	problem "version.go: missing (run from the module folder)"
else
	line=$(grep -n '^const Version = ' version.go | head -n 1 | cut -d: -f1)
	if [ -z "$line" ]; then
		problem "version.go: no line const Version = \"$version\""
	else
		code=$(sed -n "${line}s/^const Version = \"\(.*\)\"\$/\1/p" version.go)
		if [ "$code" != "$version" ]; then
			problem "version.go:$line: tradesmart.Version is \"$code\", not \"$version\""
		fi
	fi
fi

# CHANGELOG.md: the version's heading, dated. An "## [Unreleased]" section for later changes may stay.
if [ ! -f CHANGELOG.md ]; then
	problem "CHANGELOG.md: missing"
else
	headings=$(grep -n "^## \[$pattern\]" CHANGELOG.md || true)
	if [ -z "$headings" ]; then
		problem "CHANGELOG.md: no heading \"## [$version] — YYYY-MM-DD\""
	else
		# (a here-document, so problem() runs in this shell and counts)
		while IFS= read -r entry; do
			line=${entry%%:*}
			text=${entry#*:}
			if printf '%s\n' "$text" | grep -qi 'unreleased'; then
				problem "CHANGELOG.md:$line: the heading of $version says unreleased: $text"
			elif ! printf '%s\n' "$text" | grep -Eqx "## \[$pattern\] — [0-9]{4}-[0-9]{2}-[0-9]{2}"; then
				problem "CHANGELOG.md:$line: the heading of $version is not \"## [$version] — YYYY-MM-DD\": $text"
			fi
		done <<EOF
$headings
EOF
	fi
fi

# README.md: the page pkg.go.dev shows for this version says nothing is unreleased.
if [ ! -f README.md ]; then
	problem "README.md: missing"
else
	marks=$(grep -ni 'unreleased' README.md || true)
	if [ -n "$marks" ]; then
		while IFS= read -r entry; do
			problem "README.md:${entry%%:*}: says unreleased: ${entry#*:}"
		done <<EOF
$marks
EOF
	fi
fi

if [ "$problems" -ne 0 ]; then
	echo "release check FAILED: $version is not ready to release ($problems problems)" >&2
	exit 1
fi
echo "release check ok: $version (version.go, CHANGELOG.md, README.md)"
