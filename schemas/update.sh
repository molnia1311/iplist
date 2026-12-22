#!/bin/sh
# Usage: schemas/update.sh [numaflow tag] [numaplane tag]
#
# Rewrites the CRD schemas that `make manifests` validates custom resources
# against. The tags say which release of each project the cluster runs; the
# defaults are what it ran when the schemas were last moved.
#
# Needs curl, yq 4 and jq.
set -eu

numaflow_version="${1:-v1.9.0}"
numaplane_version="${2:-v1.0.0}"
cd "$(dirname "$0")/.."
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# strict adds additionalProperties: false at every node, so that a misspelled
# key fails in `make manifests` where the cluster would drop it without a word.
strict='walk(if type == "object" and has("properties")
    and (has("x-kubernetes-preserve-unknown-fields") or has("additionalProperties") or has("$ref") | not)
  then .additionalProperties = false else . end)'
schema='.spec.versions[0].schema.openAPIV3Schema'

# crd fetches one CRD's schema, made strict: project, tag, file, output
crd() {
	curl -sSf "https://raw.githubusercontent.com/$1/$2/$3" | yq -o=json "$schema" | jq -c "$strict" > "$4"
}

mkdir -p schemas/numaflow.numaproj.io schemas/numaplane.numaproj.io
for kind in pipeline:pipelines monovertex:monovertices; do
	crd numaproj/numaflow "$numaflow_version" "config/base/crds/full/numaflow.numaproj.io_${kind#*:}.yaml" \
		"schemas/numaflow.numaproj.io/${kind%%:*}_v1alpha1.json"
done

# A rollout's spec is a Pipeline or a MonoVertex that the CRD leaves open.
# Putting that schema in its place is what makes a typo inside a rollout fail.
for kind in pipeline:pipelinerollouts monovertex:monovertexrollouts; do
	name="${kind%%:*}"
	crd numaproj/numaplane "$numaplane_version" "config/crd/bases/numaplane.numaproj.io_${kind#*:}.yaml" "$work/rollout.json"
	jq -c --arg name "$name" --slurpfile inner "schemas/numaflow.numaproj.io/${name}_v1alpha1.json" \
		'.properties.spec.properties[$name].properties.spec = $inner[0].properties.spec' "$work/rollout.json" \
		> "schemas/numaplane.numaproj.io/${name}rollout_v1alpha1.json"
done
