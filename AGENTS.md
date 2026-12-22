# AGENTS.md

How to work in this repository. The rules here need judgment; everything else is a check that runs in `make check`, `make lint` or CI.

## Before pushing

Run `make check && make lint && make tidy && make vulncheck manifests` and fix what they report. CI runs the same targets, so a red pipeline here is red locally too.

`main` is protected. Push a branch, open a pull request, and mark it for auto-merge with the call in the README's *Protect `main` and auto-merge* section. Gitea merges it once the `tests` workflow passes. Mark it with `curl`, not with `gitea_pull_request_write`: the MCP tool reports a scheduled merge as an error even though it was scheduled.

## Layout

- `main.go` reads the environment and starts the service.
- `internal/server`: the routes, their middleware, and the shutdown. Add routes there; keep `/healthz` and `/readyz`, the probes use them.
- `internal/telemetry`: logs, traces and metrics. It may import only the standard library and the two telemetry libraries, so nothing from the app leaks into it.
- `internal/azure`, `internal/github`, `internal/m365`: the sources the allowlists are fetched from. Each implements `server.Source`; `main.go` passes the sources to the server.

Move anything other repositories must not import under `internal/`.

## Signals

- Log with the `log/slog` logger that `telemetry.NewLogger` returns. It writes logfmt to stdout, where Vector collects it. `fmt.Print` and the `log` package are banned.
- Traces need no code: the `OTEL_` variables in `manifests/rollout.yaml` send them to the collector, which forwards to VictoriaTraces. Log lines carry `trace_id`.
- Count and time things with `promauto.With(registry)`; the registry is served on the metrics port.

## Tests

- Time-dependent code is tested with `testing/synctest`: inside `synctest.Test` the clock is fake and jumps to the next deadline, so a two-second timeout takes no time. `time.Sleep` is banned.
- Coverage must stay above `COVER_MIN` in the Makefile. Raise the floor as tests are added; lowering it keeps less tested code.
- A lint finding is fixed, never silenced: `rules_test.go` fails on any `//nolint`. When a rule is wrong, change it in `.golangci.yml`, in the open.

## Where things are decided

- `Makefile`: the only list of gates. CI calls its targets; do not add `go vet` or `go test` to a workflow directly.
- `go.mod`: the Go version. `pins_test.go` fails if the Dockerfile or the CI images disagree with it.
- `Makefile` version variables: golangci-lint, govulncheck and kubeconform. Renovate updates them together with the CI images.
- `.golangci.yml`: the banned imports and identifiers, and the message that says what to use instead.
- `manifests/`: what Argo CD deploys, one file per Kind and named after it in lowercase. More than one file of a Kind go in `<kind>.d/`, singular. `make manifests` and `manifests_test.go` check it.
- `schemas/`: CRD schemas that `make manifests` has no online source for. They are one cluster version; `schemas/update.sh` rewrites them when it moves.

## When the same correction comes up twice

Make it a check, in this order:

1. Change the API or the layout so the mistake cannot be made.
2. Add a lint rule or a test whose message says how to fix it.
3. Only when it needs judgment, add a line here.

A comment explaining why a workaround is acceptable is not a fix.
