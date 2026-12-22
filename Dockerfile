# Multi-stage build. Static binary, minimal runtime image.
# GO_VERSION must match the go line in go.mod; pins_test.go enforces it.
# The build stage is pinned by digest, and the digest decides which Go builds
# the binary. The first RUN fails when the image no longer matches GO_VERSION.

ARG GO_VERSION=1.27

FROM golang:${GO_VERSION}-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG GO_VERSION
ARG BINARY=iplist
WORKDIR /src

RUN go env GOVERSION | grep -Eqx "go${GO_VERSION}(\.[0-9]+)?" || { echo "GO_VERSION is ${GO_VERSION} but the pinned image has $(go env GOVERSION); update the digest or the version"; exit 1; }

# Cache dependencies separately from source
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# Builds the binary at the repo root. Add cmd/<name> only for a second binary,
# and change this path with it.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/${BINARY} .

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG BINARY=iplist
COPY --from=build /out/${BINARY} /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
