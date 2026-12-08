# Development image for the TradeSmart Go SDK: the official Go image (Debian, so the race detector's cgo
# works) plus the pinned analysis tools. compose.yaml mounts the repository over /repo at run time and keeps
# the module and build caches in named volumes, so nothing is installed on the host and code changes need no
# rebuild.
#
# Each base image is pinned by exact patch tag and digest (the multi-platform index), so a re-push of the same
# tag never changes the toolchain unnoticed. The GO build argument picks one stage: 1.27 (the default; the
# `deps`, `dev` and `live` services) or 1.26 (the `go126` service, the floor).
ARG GO=1.27

# golang:1.27.4 (Debian bookworm)
FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS go1.27
# golang:1.26.11 (Debian bookworm)
FROM golang:1.26.11@sha256:dd1390438221f8eeb6ac8d2c298a22a55a7212a09d2e66bee100f6103e036d62 AS go1.26

FROM go${GO} AS dev
ENV GOTOOLCHAIN=local \
    GOTELEMETRY=off
# The pinned tools go to /usr/local/bin in their own layer, built with the image's default module and build
# caches (removed afterwards), before GOMODCACHE and GOCACHE point at the volume paths: the volumes mounted
# over /gomod and /gocache at run time never hide them.
#   golangci-lint v2.15.0         lint and format checks (.golangci.yml)
#   govulncheck v1.10.0           golang.org/x/vuln, the merge and release gates (needs network: `deps`)
#   gorelease (golang.org/x/exp v0.0.0-20261201173642-769317750722)   the release gate's API compatibility report
RUN GOBIN=/usr/local/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 \
    && GOBIN=/usr/local/bin go install golang.org/x/vuln/cmd/govulncheck@v1.10.0 \
    && GOBIN=/usr/local/bin go install golang.org/x/exp/cmd/gorelease@v0.0.0-20261201173642-769317750722 \
    && go clean -cache -modcache
# The services run as root on a checkout mounted at /repo that another user may own (a Linux CI runner's
# checkout belongs to uid 1001). git refuses such a repository ("dubious ownership"), and then Go's VCS
# stamping fails `go build` of a main package (`go build ./examples/...`). /repo is the git root in both
# layouts: the monorepo (compose.yaml mounts .. there) and the public repository (its compose.yaml mounts .).
RUN git config --system --add safe.directory /repo
ENV GOMODCACHE=/gomod \
    GOCACHE=/gocache \
    GOLANGCI_LINT_CACHE=/gocache/golangci-lint
# Tests read shared vectors from ../specifications, so the module lives one level below /repo.
WORKDIR /repo/sdk-go
CMD ["go", "test", "-race", "./..."]
