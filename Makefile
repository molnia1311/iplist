.PHONY: check lint fmt idioms fix vet build test tidy vulncheck manifests clean

# Versions are pinned once, and pins_test.go fails when other files disagree:
#   Go            go.mod             Dockerfile GO_VERSION and the CI images must match it
#   golangci-lint LINT_VERSION       the CI lint image must match it
# The tools run with `go run` are pinned here as well; Renovate updates them.
LINT_VERSION := v2.16.0
VULNCHECK_VERSION := v1.11.0
KUBECONFORM_VERSION := v0.8.0
# The Kubernetes version the manifests are validated against: the cluster's.
KUBERNETES_VERSION := 1.32.4
LINT_MODULE := github.com/golangci/golangci-lint/v2/cmd/golangci-lint
LINT_ARGS := run ./...
# Coverage floor for the whole module, in percent. Raise it as tests are added;
# lowering it to make a change pass keeps less tested code.
COVER_MIN := 65

# `check` uses only the Go toolchain — runs anywhere Go is installed.
check: fmt idioms vet build test

# `lint` runs golangci-lint at LINT_VERSION. A binary of that version on PATH is
# used as is (CI's image has one). Otherwise the pinned version is built with
# `go run`, using the project's own toolchain; the first build is slow.
lint:
	@if [ "$$(golangci-lint version --short 2>/dev/null | tr -d v)" = "$(LINT_VERSION:v%=%)" ]; then \
	golangci-lint $(LINT_ARGS); \
	else \
	echo "golangci-lint $(LINT_VERSION) is not on PATH; building it with go run"; \
	GOTOOLCHAIN="$$(go env GOVERSION)" go run $(LINT_MODULE)@$(LINT_VERSION) $(LINT_ARGS); \
	fi

fmt:
	gofmt -w .
	@test -z "$$(gofmt -l .)" || { echo "unformatted files:"; gofmt -l .; exit 1; }

# `idioms` fails while `go fix` would change code. `fix` applies the changes.
idioms:
	@go fix -diff ./... || { echo "go fix failed. Its output above is a suggestion, which make fix applies, or a load error, which make fix cannot"; exit 1; }

fix:
	go fix ./...

vet:
	go vet ./...

# `-o /dev/null` compiles every package and writes nothing, so no binary is
# left behind in the working tree.
build:
	go build -o /dev/null ./...

# Tests run in a shuffled order, so a test that depends on another's side
# effects fails here instead of in production.
test:
	go test -race -shuffle=on -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | awk -v min=$(COVER_MIN) '/^total:/ { pct = $$3; sub(/%/, "", pct); printf "coverage %s%% (floor %d%%)\n", pct, min; if (pct + 0 < min) exit 1 }'

# `-diff` prints what tidy would change and fails on any output. It needs no git,
# so it cannot pass vacuously on a tree that has no commit yet.
tidy:
	@go mod tidy -diff || { echo "go.mod/go.sum not tidy: run go mod tidy"; exit 1; }

# `vulncheck` reports vulnerabilities in dependencies that this module's code
# can reach. It needs the network, for the vulnerability database.
vulncheck:
	GOTOOLCHAIN="$$(go env GOVERSION)" go run golang.org/x/vuln/cmd/govulncheck@$(VULNCHECK_VERSION) ./...

# `manifests` validates what Argo CD applies from manifests/: the built-in kinds
# against the Kubernetes schema, and custom resources against schemas/. That
# holds the Numaflow and Numaplane ones, which no online catalog carries, and
# falls through to Datree's CRDs-catalog for the rest, which tracks their
# published CRDs. The
# summary it prints must say Skipped: 0. It needs the network, for the schemas.
manifests:
	GOTOOLCHAIN="$$(go env GOVERSION)" go run github.com/yannh/kubeconform/cmd/kubeconform@$(KUBECONFORM_VERSION) -kubernetes-version $(KUBERNETES_VERSION) -strict -ignore-missing-schemas -summary \
		-schema-location 'schemas/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		-schema-location default \
		-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		manifests

clean:
	go clean
