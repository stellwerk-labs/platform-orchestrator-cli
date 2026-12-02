# Release inspection decisions

## 2026-10-17: keep client image corrections generic

Scope Buildx Git discovery suppression to the precompiled image build subprocess;
do not change ambient release tooling or the producer statement. Select a
platform manifest through the tagged OCI index when copying for image SBOMs,
and validate that ORAS retained the exact manifest descriptor and media type.
The runtime-home scanner allowance applies only to the byte-identical pinned
Distroless nonroot layer metadata on either target architecture. All other
paths, bytes, and scanner checks remain mandatory. The public CI test job must
install the already-pinned ORAS binary before running the real regression.


## 2026-10-12: inspect exact OCI JSON without ambiguity

Retain original layout marker, transport index, image index, manifests and
configs in the scanned inspection tree. Keep decoded JSON projections too:
original bytes alone would miss private references written with JSON escapes.
Reject duplicate object keys at every nesting level before admitting OCI JSON,
including duplicates whose key spellings differ only by escape sequences.
The producer and publisher reinspection use the same export-and-scan boundary.
No image rebuild, new scanner exception or publication-order change is involved.

## 2026-10-12: restore the existing Cosign v2 interface

Both release paths use official `sigstore/cosign-installer` v3.10.1, immutable
commit `7e8b541eb2e61bf99390e1afd4be13a184e9ebc5`, with explicit
`cosign-release: v2.6.1`. The official tag resolves to this verified commit;
its action implementation checksum-verifies the same bootstrap version.
This preserves the existing separate certificate/signature assets and GitHub
OIDC identity verification. Switching to Cosign v3 bundle delivery is outside
this correction. No keyless signing or transparency-log operation was tested.

Sources:

- [Immutable installer implementation](https://github.com/sigstore/cosign-installer/blob/7e8b541eb2e61bf99390e1afd4be13a184e9ebc5/action.yml)
- [Cosign v2.6.1 blob-signing contract](https://github.com/sigstore/cosign/blob/v2.6.1/doc/cosign_sign-blob.md)

The installed official Darwin/arm64 binary matched action and release-asset
SHA256 `54047052cf46f40a5c3c95a510db276e164ba77e096aea1ca1b733f770359689`.
Its version and help expose the existing sign-blob and verify-blob flags.
The Linux/amd64 asset digest independently matches the action bootstrap pin
`064954c5d8c7e3b28188eee5b1727b31c411550bc5fefd41aa672d3c761d103a`;
that platform binary was not executed locally.

## 2026-10-31: local read-only MCP metadata

Use official `github.com/modelcontextprotocol/go-sdk` v1.8.0 (reviewed upstream
pin), typed handlers and generated CP clients. Keep the existing Go directive and
release toolchain pins. Expose eight fixed metadata tools over stdio only, with
explicit organization/project/module scope. Metadata DTOs exclude schema values,
configuration, code, outputs, labels, arbitrary descriptions and status messages.
A dedicated transport avoids CLI debug-body logging, rejects non-GET requests,
redirects and nonconfigured origins, bounds bodies and requires an existing
Bearer token even on localhost. This avoids synthesizing a privileged internal
identity. Root hooks skip version checks and interactive setup for MCP; the
configuration resolver remains shared with normal CLI commands.

The inherited module graph selected andybalholm/brotli v1.1.0. After verifying
upstream GHSA-c9gr-gmg4-2vqv and official v1.2.7 proxy/SumDB provenance, narrowly
pin v1.2.7 in this private branch. It is not an octl application package dependency
according to `go mod why -m`; the inherited/tool graph still must meet the user's
unaffected-dependency condition. The SDK did not introduce Brotli. Do not modify
the already published v2.2.0 source or artifacts.

## 2026-11-01: MCP release route

Release MCP as part of the normal CLI, with explicit opt-in through `mcp serve`.
Use the existing protected PR and main-push publisher rather than creating an
additional tag or manual publisher. Keep the previously released CLI immutable.

## 2026-11-13: Managed deployment logs

Managed deployment logs default to server-owned encryption. `--print-logs-key` explicitly selects caller-owned encryption; context fixture keys never implicitly select it. `octl logs` requests authenticated decryption, while `--encrypted` preserves ciphertext downloads. No automatic fallback changes key ownership.


## 2026-11-13: CLI 2.5.0 public contracts

Consolidate managed-log behavior into 2.5.0 notes and remove the superseded draft. Pin the public CP c5d1b57 contract and regenerate with existing oapi-codegen v2.8.0, preserving optional catalogue fields. Mark DP 6eea872 as public after shared/v3.3.0 qualification. IAM dc0f37d retains byte-identical schema, so only its verification revision changes. Keep coordinated server qualification separate from SDK public availability.

## Native pipeline source export

Prepare Native pipeline application changes as a source export with all product code, tests, documentation and release controls retained.

## 2026-11-25: Pipeline RC documentation

Mark Deployment Pipelines as an RC feature, separate from the current stable release.
Preserve direct Apply as the built-in default; publishing a recipe alone changes no default.
This documentation correction changes no runtime, schema, dependency or RC version
and does not invalidate the existing functional qualification.

## 2026-12-02: Environment hand-over command

`octl environments hand-over-runner <project-id> <environment-id>` calls the Data
Plane's `handOverEnvironmentRunner`. Actions on an object type live in a plural
noun group (`octl deployments cancel-queued`, `octl plugin-manager disable`) while
reads stay under `octl get`, so the command opens an `environments` group. Its name
mirrors the route, which the Data Plane operator doc uses. Rejected: a top-level
verb like `rollback` (deployment workflows), `octl deployments` (wrong noun) and
`octl update environment` (Core fields).

Flags follow existing names: positional project and environment with `--org`,
`--runner` (as in runner-rule filters), required `--reason`, `--dry-run`,
`--no-prompt` and the group's `-o json|yaml`. `--attest-legacy-writers-stopped`
spells out the API field because it is an attestation. A real run confirms like
`delete environment`: an irreversibility warning, then the operator types
`<project>/<env>`. A dry run never prompts. No bulk mode.

Every 5xx or transport error of a real run reports an unknown outcome, not only
503: the Data Plane answers 500 when Core committed but its own record failed, and a
dropped connection after sending is equally unknown. Repeating the same command
finishes or clears the hand-over. A dry run records nothing, so its failure says so
instead of warning about a fence. A refusal lists every blocker the answer
carries (the Data Plane's, then Core's first failed precondition) with deployment
IDs and exits 1; a passing dry run exits 0, so scripts can gate on it.

The Data Plane contract with this route is unpublished (local DP commit
`aef7015`). The commits hold only command, tests and docs; the vendored spec, its
regenerated client and the `local-candidate` SOURCE.md stay uncommitted until the
Data Plane publishes, then are pinned through the usual public-source process.

## 2026-12-02: Hand-over API polish in the CLI

The Data Plane contract moved to local commit `d47063d`, which distinguishes what
the CLI could only guess before. The CLI keys every next step on codes, never on
message text:

- 503 `deployment_admission_unavailable`: nothing was recorded, run the command
  again later. 503 `handoff_outcome_unknown`, also from a dry run over a prepared
  hand-over: the environment is fenced, run the command without `--dry-run` to
  finish or clear it. A transport error or another 5xx on a real run stays
  "unknown" and points to the read; on a dry run it says nothing was recorded.
- Blocker `runner_stop_unproven` adds a line naming
  `--attest-legacy-writers-stopped`; `outcome_unreconciled` names
  `octl deployments acknowledge-outcome <deployment-id>` when the blocker carries
  a deployment ID. The observation fence carries none and the CLI has no command
  for it, so it keeps the Data Plane's message alone.
- Summaries show `state`. A dry run answering a prepared record says the
  hand-over is already prepared and the environment fenced (yellow, exit 0, as
  Core would commit it now). When the record's reason differs from the trimmed
  `--reason` (the Data Plane trims it), the CLI says the recorded reason applies.

The read is `octl get environment-hand-over <project-id> <environment-id>`: reads
live under `get`, whose nouns name object types (`environment`,
`deployment-queue-item`, `runner-rule`), and the record is the environment's
hand-over (`EnvironmentHandoff`); `hand-over-runner` names the action. Its 404
fails like every other `get`, with exit 1, and the CLI appends the server message
because the Data Plane answers `HTTP-404` both for no hand-over and for a missing
environment. The table shows id, state, both Runners, anchor, creation, actor
(who fenced the environment) and reason; the Core epoch stays in `-o yaml`.
