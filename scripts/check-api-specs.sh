#!/usr/bin/env bash
set -euo pipefail

readonly iam_revision=dc0f37d3fa0fc98e2cb564f7a416580e6c705718
temp_dir="$(mktemp -d)"
readonly temp_dir
trap 'rm -rf -- "$temp_dir"' EXIT

check_spec() {
  local repository="$1"
  local revision="$2"
  local vendored_spec="$3"
  local local_spec="${4:-}"
  local source_file="${5:-openapi/spec.yaml}"
  local repository_name="${repository##*/}"
  local downloaded_spec="$temp_dir/$repository_name.yaml"
  local normalized_vendored="$temp_dir/$repository_name-vendored.yaml"
  local normalized_downloaded="$temp_dir/$repository_name-downloaded.yaml"

  if [ -n "$local_spec" ]; then
    cp "$local_spec" "$downloaded_spec"
  else
    curl --fail --silent --show-error --location \
      "https://raw.githubusercontent.com/$repository/$revision/$source_file" \
      --output "$downloaded_spec"
  fi

  awk 'NF { while (blank > 0) { print ""; blank-- } print; next } { blank++ }' "$vendored_spec" >"$normalized_vendored"
  awk 'NF { while (blank > 0) { print ""; blank-- } print; next } { blank++ }' "$downloaded_spec" >"$normalized_downloaded"

  if ! cmp --silent "$normalized_vendored" "$normalized_downloaded"; then
    echo "$vendored_spec differs from $repository@$revision/$source_file" >&2
    return 1
  fi
}

# source_value FILE LABEL prints the value of the single "- LABEL: `value`" line.
source_value() {
  local value
  value="$(sed -n "s/^- $2: \`\([^\`]*\)\`\$/\1/p" "$1")"
  if [[ -z "$value" || "$value" == *$'\n'* ]]; then
    echo "$1 must record exactly one $2" >&2
    return 1
  fi
  printf '%s\n' "$value"
}

check_spec_sha() {
  local vendored_spec="$1"
  local expected_sha="$2"
  local label="$3"
  local actual_sha
  actual_sha="$(shasum -a 256 "$vendored_spec" | awk '{print $1}')"
  if [[ "$actual_sha" != "$expected_sha" ]]; then
    echo "$label: $vendored_spec SHA-256 $actual_sha does not match recorded $expected_sha" >&2
    return 1
  fi
}

# Each vendored contract records its source and digest in SOURCE.md.
cp_revision="$(source_value clients/platform-orchestrator-cp/SOURCE.md Commit)"
cp_spec_sha="$(source_value clients/platform-orchestrator-cp/SOURCE.md 'File SHA-256')"
check_spec_sha clients/platform-orchestrator-cp/spec.yaml "$cp_spec_sha" "Core contract"
cp_qualification="$(source_value clients/platform-orchestrator-cp/SOURCE.md Qualification)"
if [[ "$cp_qualification" == local-candidate && -z "${CP_SPEC_PATH:-}" ]]; then
  echo "Unpublished Core candidate requires explicit CP_SPEC_PATH for local qualification." >&2
  exit 1
fi
dp_revision="$(source_value clients/platform-orchestrator-dp/SOURCE.md Commit)"
dp_spec_sha="$(source_value clients/platform-orchestrator-dp/SOURCE.md 'File SHA-256')"
check_spec_sha clients/platform-orchestrator-dp/spec.yaml "$dp_spec_sha" "Data Plane contract"
rollouts_spec_sha="$(source_value clients/progressive-rollouts/SOURCE.md 'File SHA-256')"
check_spec_sha clients/progressive-rollouts/spec.yaml "$rollouts_spec_sha" "Progressive Rollouts contract"

dp_qualification="$(source_value clients/platform-orchestrator-dp/SOURCE.md Qualification)"
if [[ "$dp_qualification" == local-candidate && -z "${DP_SPEC_PATH:-}" ]]; then
  echo "Unpublished Data Plane candidate requires explicit DP_SPEC_PATH for local qualification." >&2
  exit 1
fi

# Pipeline lifecycle and directional defaults use Core's separate public contract.
pipeline_revision="$(source_value clients/pipelines/SOURCE.md Commit)"
if [[ "$pipeline_revision" == local-candidate-* && -z "${PIPELINES_SPEC_PATH:-}" ]]; then
  echo "Unpublished pipeline candidate requires explicit PIPELINES_SPEC_PATH for local qualification." >&2
  exit 1
fi
check_spec_sha clients/pipelines/spec.yaml "$(source_value clients/pipelines/SOURCE.md 'File SHA-256')" "Pipeline contract"

check_spec stellwerk-labs/platform-orchestrator-cp "$cp_revision" clients/platform-orchestrator-cp/spec.yaml "${CP_SPEC_PATH:-}"
check_spec stellwerk-labs/platform-orchestrator-dp "$dp_revision" clients/platform-orchestrator-dp/spec.yaml "${DP_SPEC_PATH:-}"
check_spec stellwerk-labs/platform-orchestrator-iam "$iam_revision" clients/platform-orchestrator-iam/spec.yaml

check_spec stellwerk-labs/platform-orchestrator-cp "$pipeline_revision" clients/pipelines/spec.yaml "${PIPELINES_SPEC_PATH:-}" openapi/pipelines.yaml

settings_revision="$(source_value clients/platformsettings/SOURCE.md Commit)"
check_spec_sha clients/platformsettings/spec.yaml "$(source_value clients/platformsettings/SOURCE.md 'File SHA-256')" "Platform settings contract"
check_spec stellwerk-labs/platform-orchestrator-cp "$settings_revision" clients/platformsettings/spec.yaml "" openapi/installation-maintenance.yaml
