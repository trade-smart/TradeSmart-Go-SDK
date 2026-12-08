#!/bin/sh
# Fails when the statement coverage of the library packages in a coverage profile is below the floor. The
# library is the module root package, analytics and greeks; the package-main folders (examples/, scripts/,
# cmd/, tests/) are programs, not library, and are left out. The floor is the library total measured when it
# was set, rounded down to a whole percent; raise it when coverage grows, never lower it.
# Run from sdk-go/ after the race test line of the development gate:
#   docker compose run --rm dev go test -race -shuffle=on -coverprofile=coverage.out ./...
#   docker compose run --rm dev sh scripts/coverfloor.sh               # reads coverage.out
#   docker compose run --rm dev sh scripts/coverfloor.sh other.out     # another profile
set -eu

FLOOR=94
MODULE=github.com/trade-smart/TradeSmart-Go-SDK/v2
profile=${1:-coverage.out}

if [ ! -s "$profile" ]; then
	echo "coverage floor: no coverage profile $profile (run the race test line with -coverprofile first)" >&2
	exit 1
fi

# Each profile line is "<import path>/<file>.go:<block> <statements> <count>". A block counts once (the
# highest count wins if it appears more than once); it is covered when its count is above 0.
counts=$(awk -v module="$MODULE" '
	NR == 1 { next }
	{
		split($1, part, ":")
		file = part[1]
		if (index(file, module "/") != 1) next
		rel = substr(file, length(module) + 2)
		n = split(rel, seg, "/")
		if (!(n == 1 || (n == 2 && (seg[1] == "analytics" || seg[1] == "greeks")))) next
		stmts[$1] = $2
		if (!($1 in count) || $3 > count[$1]) count[$1] = $3
	}
	END {
		all = 0; covered = 0
		for (b in stmts) { all += stmts[b]; if (count[b] > 0) covered += stmts[b] }
		if (all == 0) exit 1
		printf "%d %d", covered, all
	}' "$profile") || {
	echo "coverage floor: no library statements in $profile" >&2
	exit 1
}

# The exact total is compared with the floor (covered x 100 >= floor x all, so 93.96 is below 94, never
# rounded up to it); the message shows the total cut to one decimal.
set -- $counts
shown=$(awk -v covered="$1" -v all="$2" 'BEGIN { printf "%.1f", int(covered * 1000 / all) / 10 }')

if awk -v covered="$1" -v all="$2" -v floor="$FLOOR" 'BEGIN { exit !(covered * 100 >= floor * all) }'; then
	echo "coverage floor ok: library total $shown% >= floor $FLOOR%"
else
	echo "coverage floor FAILED: library total $shown% ($1 of $2 statements) < floor $FLOOR%" >&2
	exit 1
fi
