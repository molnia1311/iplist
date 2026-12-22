# iplist

iplist serves line-delimited IPv4 allowlists over HTTP. It fetches them from GitHub, Azure and Microsoft 365, keeps them in memory, and fetches them again every hour.

## Endpoints

| Route | Serves |
|---|---|
| `GET /` | the routes, with one path per allowlist there is |
| `GET /github` | the IPv4 CIDRs of GitHub, from its meta API |
| `GET /azure/{tag}` | the IPv4 CIDRs of the Azure Service Tag `{tag}`, such as `/azure/AzureBotService`. The tag ignores case. |
| `GET /m365/{area}` | the IPv4 CIDRs of a Microsoft 365 service area, such as `/m365/exchange` or `/m365/microsoftteams` |
| `GET /healthz`, `GET /readyz` | the probes |

A list answers one prefix per line. A list that was never fetched answers 503, saying why; once fetched, the last good list is served even while its source fails. A path there is no list for answers 404, and so does a list a source named but never returned, once that source has been fetched successfully. `/readyz` answers 503 until every source has been fetched once, whether or not that succeeded.

The sources:

- GitHub meta API: https://api.github.com/meta
- Azure Service Tags, Public Cloud: https://www.microsoft.com/en-us/download/details.aspx?id=56519
- Microsoft 365 web service: https://endpoints.office.com/endpoints/Worldwide

## Gates

| Command | What it does |
|---|---|
| `make check` | `gofmt`, a `go fix` gate, `go vet`, `go build`, `go test -race -shuffle=on` with a coverage floor. Go toolchain only. |
| `make lint` | golangci-lint at `LINT_VERSION`: the standard analyzers, the banned imports and identifiers, security rules, test hygiene. |
| `make tidy` | Fails if `go.mod` or `go.sum` would change. |
| `make vulncheck` | Vulnerabilities in dependencies that this code can reach. |
| `make manifests` | Validates `manifests/`: built-in kinds against the Kubernetes `KUBERNETES_VERSION` schema, custom resources against the schemas in `schemas/` or [Datree's CRDs-catalog](https://github.com/datreeio/CRDs-catalog). |

CI runs all of them on every push, pull request and tag. `pins_test.go`, `rules_test.go` and `manifests_test.go` are part of `make check`.

`go fix` rewrites code to the idioms of the Go version in `go.mod`: `interface{}` to `any`, old loops to `range` over an integer, `errors.As` to `errors.AsType`, and so on. The gate fails while it has a suggestion; `make fix` applies them.

## What the service emits

| Signal | How | Where it ends up |
|---|---|---|
| Logs | `log/slog` with a text handler, which is logfmt, on stdout | Vector collects the container's stdout |
| Traces | OpenTelemetry, configured by the standard `OTEL_` variables | the `telemetry` collector on `:4318`, which forwards to VictoriaTraces |
| Metrics | a Prometheus registry, served as `/metrics` on the metrics port | `manifests/vmservicescrape.yaml` has VictoriaMetrics scrape it |

Tracing is off until `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set. Each request is logged with its route, status, duration and `trace_id`, which links the log line to its trace.

Besides the HTTP metrics, the registry holds one series per allowlist, with `list` the allowlist's name, `source:list`:

| Metric | Type | Labels | Description |
|---|---|---|---|
| `iplist_prefixes_total` | gauge | `list` | Number of IPv4 prefixes cached for each allowlist. |
| `iplist_fetch_total` | counter | `list`, `status` | Total number of fetch attempts per allowlist and outcome. |
| `iplist_last_success_timestamp` | gauge | `list` | Unix timestamp of the last successful fetch for each allowlist. |
| `iplist_staleness_seconds` | gauge | `list` | Seconds since the last successful fetch for each allowlist. |

`status` is `success` or `failure`. A failed fetch is counted against every list of its source, even before one succeeded; the other three appear with a list's first successful fetch.

| Variable | Default | |
|---|---|---|
| `HTTP_ADDR` | `:8080` | the allowlist routes |
| `METRICS_ADDR` | `:9090` | `/metrics` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `SHUTDOWN_TIMEOUT` | `10s` | how long in-flight requests may finish |
| `REFRESH_INTERVAL` | `1h` | how often the sources are fetched |
| `FETCH_TIMEOUT` | `30s` | how long a request to a source may take |

## What is banned

`.golangci.yml` lists it all, and each rule's message says what to use instead:

- **Printing:** `fmt.Print*`, `print`, the `log` package and other logging libraries. Log with `log/slog`.
- **Sleeping:** `time.Sleep`. Use `testing/synctest` in a test, a timer or ticker in a service.
- **Serving:** `http.ListenAndServe`, `http.DefaultServeMux`. Use the server's `Run` and mux, which set timeouts and drain on shutdown.
- **Exiting:** `os.Exit` and `log.Fatal` outside `main`.
- **Superseded packages:** `io/ioutil`, `math/rand`, `golang.org/x/net/context`, `github.com/pkg/errors`.
- **Leaky telemetry:** `internal/telemetry` may import only the standard library and the two telemetry libraries.

A lint finding is fixed, never silenced: `//nolint` fails `make check`.

To ban something else, add a line under `linters.settings.depguard.rules` (an import) or `linters.settings.forbidigo.forbid` (a function or identifier), with its message.

## Where versions are pinned

| What | Pinned in | Must agree with |
|---|---|---|
| Go | `go.mod`, the `go` line | `GO_VERSION` in the Dockerfile and the `golang:` images in CI |
| golangci-lint | `LINT_VERSION` in the Makefile | the golangci-lint image in CI |
| govulncheck, kubeconform | version variables in the Makefile | nothing; Renovate updates them |
| Numaflow and Numaplane CRD schemas | `schemas/` | the cluster's versions of them; nothing checks this, `schemas/update.sh` rewrites them |
| Base images | digests in the Dockerfile and CI | Renovate keeps them current |

`pins_test.go` enforces the first two rows. An agent with an older Go downloads the version in `go.mod` the first time it runs.

The `golang` build stage in the Dockerfile is pinned by digest, and that digest decides which Go builds the binary. If `GO_VERSION` is bumped without the digest following, the Docker build fails with a message saying so. Renovate moves the version and the digest together in its own updates.

The coverage floor is `COVER_MIN` in the Makefile.

## Protect `main` and auto-merge

`main` accepts no direct pushes, and a pull request merges by itself once its `tests` workflow passed. Apply this once per repository with an owner's token; agent machines have it as `$GITEA_ACCESS_TOKEN`:

```
curl -X POST -H "Authorization: token $GITEA_ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  https://git.stellar.study/api/v1/repos/<owner>/myapp/branch_protections \
  -d '{
    "branch_name": "main",
    "enable_push": false,
    "enable_status_check": true,
    "status_check_contexts": ["ci/woodpecker/pr/tests"],
    "required_approvals": 0,
    "apply_to_admins": false
  }'
```

- `enable_push: false` is what turns `main` into pull-request-only. Gitea has no separate "require pull request" switch.
- `ci/woodpecker/pr/tests` is Woodpecker's name for the `tests` workflow on a pull request: `ci/woodpecker/pr/<workflow>`. `build` does not run on pull requests, so it is not required.
- `required_approvals: 0` lets the pull request merge once the check passes. Raise it to require a review.
- `apply_to_admins: false` lets administrators still push. Set it to `true` to bind them as well.

To mark a pull request for auto-merge, tick **Auto Merge** in the web UI, or call the API:

```
curl -X POST -H "Authorization: token $GITEA_ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  https://git.stellar.study/api/v1/repos/<owner>/myapp/pulls/<number>/merge \
  -d '{"do": "merge", "merge_when_checks_succeed": true, "delete_branch_after_merge": true}'
```

Gitea merges it when the required check succeeds. Renovate marks its own pull requests this way (`automerge` in `renovate.json`), except major updates.

## Deploy

`manifests/` holds what runs in the cluster:

- `rollout.yaml`: an Argo Rollouts `Rollout`, with the image, probes on `/healthz` and `/readyz`, and the `OTEL_` variables.
- `service.yaml`: the `Service` in front of it, with an `http` port and a `metrics` port.
- `vmservicescrape.yaml`: has VictoriaMetrics scrape the `metrics` port.

An Argo CD ApplicationSet applies the directory of every repository that has one. The files carry no namespace; the ApplicationSet sets it.

Every file in `manifests/` is named after the Kind it holds, in lowercase: `rollout.yml`, `service.yaml`. A file holds objects of one Kind. When a Kind needs more than one file, they go in a folder named after it with `.d`, singular: `pipelinerollout.d/one.yml` and `pipelinerollout.d/two.yml`. `manifests_test.go` fails `make check` on any other shape, with a message that says what to rename.

All three files are validated against real schemas, so a field a `Rollout` does not have fails in CI instead of in Argo CD. A `Rollout` has no rolling update strategy: canary without steps is the documented equivalent, and that is what `rollout.yaml` uses.

A Numaflow `Pipeline` or `MonoVertex`, and a Numaplane `PipelineRollout` or `MonoVertexRollout`, in `manifests/` validate against the schemas in `schemas/`, because no online catalog carries either. They are Numaflow `v1.9.0`'s and Numaplane `v1.0.0`'s with `additionalProperties: false` added at every node, so a misspelled key fails here where the cluster would drop it without a word. A rollout's schema has the pipeline's inside it, so a typo in a rollout fails too.

`schemas/update.sh <numaflow tag> <numaplane tag>` rewrites them for another pair of versions. It needs `curl`, `yq` 4 and `jq`.

The image in `rollout.yaml` is what runs. Keel does not watch Rollouts, so a new image deploys when the tag in that file changes. For a project, pin a release tag (`X.Y.Z`, published by pushing `vX.Y.Z`) and let Renovate raise it; `:latest` only moves when a pod restarts.

## Release

Push a semver tag (`vX.Y.Z`) on the default branch. The `build` workflow publishes `X`, `X.Y`, `X.Y.Z` and `latest` to the Gitea registry.
