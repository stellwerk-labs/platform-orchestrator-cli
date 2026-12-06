# Release inspection learnings

- A digest-only ORAS copy can change an OCI image manifest descriptor into a
  different media type. Copy from the tagged index with an explicit platform,
  then validate the descriptor consumed by the SBOM generator.
- A base-image home path can occur in archived layer metadata without being a
  host-home disclosure. An exception needs exact path, byte hash, layer digest
  and entry-list agreement, with the original artifact bytes retained.
- Buildx may inspect the enclosing worktree even when the build context only
  contains compiled inputs. Disable that incidental Git discovery for Buildx
  alone, not for the broader release process.


- JSON parsing and reserialization are not byte-preserving scans. Duplicate
  keys can discard an earlier value; strict parsing must reject that ambiguity.
  Keep both original and decoded forms to cover raw and escaped content.
- Exercise the producer's real scan boundary and publisher reinspection, not
  only parser helpers. Digest-valid fixture graphs must update their manifest
  references and attached attestation subjects together.
- Clean checkouts need the normal `make generate` step for ignored client mocks
  and the verified collector on PATH before `make test`. Missing prerequisites
  are not reasons to change product code or skip required behavior.
- Use `finally` for per-subtest fixture cleanup so a deliberately failing
  mutation does not turn later subtests into output-directory errors.
- Verify immutable action commits against their official repository and inspect
  their implementation. A plausible forty-character pin can still be nonexistent.

## 2026-10-31: MCP integration

Cobra traversal hooks are explicitly enabled in main, so child pre-run handlers
alone cannot isolate stdio startup from root version checks/client setup. A tree
annotation bypasses root pre/post hooks. The stable source export omits ignored
client mocks; `make generate` is needed before existing command tests compile.
The module catalogue endpoint exposes stable module identities without fetching
legacy inline module source. SDK typed struct schemas reject additional fields.
Use the CI-pinned lint version; newer local lint versions produce different gates.
Resource Type `output_schema` is JSON Schema, so output field counts must inspect
its `properties` object, not count top-level schema keywords. Wire fixtures should
represent the real contract, including `type`, `properties` and other keywords.

## 2026-11-13: Managed deployment logs

DP client generation is `go generate ./clients/platform-orchestrator-dp`, using pinned oapi-codegen and mockgen. An unreleased coordinated API snapshot must be marked candidate provenance until its immutable public commit is available.


## 2026-11-13: API provenance after SDK publication

A public nested SDK tag makes its immutable parent-source API contract reachable, but does not prove a released server. Run the existing public check-api-specs gate and official generator rather than retaining local-candidate provenance or editing generated models. The normal generator also refreshes ignored mocks needed by command tests.

## Native pipeline source export

Keep the released application source and its public SDK contracts aligned; preserve existing compatibility exports.

## 2026-11-25: Pipeline RC documentation

Put availability guidance at feature entry points and keep operational limits explicit.
Customer guidance must avoid internal experiment history and private environment details.
For generated documentation, preserve notices in the source templates while retaining
dynamic schemas, examples and imports.

## 2026-12-01: Plugin installation as plan and apply

A Plugin Manager writer chains revisions only when every write follows the revision of its answer: registering a package did not, which a single-step command never showed.
An unquoted all-digit SHA-256 in a values file is a YAML number, for Helm as for the CLI; chart authors must quote hashes.
Tests for external programs put one stub script on PATH as both kubectl and helm. It answers from a directory per kube context, so a call without the plan's context finds nothing and fails. The pinned golangci-lint needs the pinned Go toolchain to run.

## 2026-12-02: Plugin packages with their plugin manifest

testifylint's encoded-compare flags `require.Equal` on JSON-looking strings, also as `[]byte`. Where the exact bytes are the point, suppress it with that reason: `JSONEq` accepts a re-encoding.
Run the pinned lint before every commit, not only before the last: a finding in an earlier local commit can then only be fixed by another commit, since history is not rewritten.
A `local-candidate` Core contract makes `make check-api-specs` and `TestCoreContractMatchesRecordedSource` need `CP_SPEC_PATH` (the Control Plane's `openapi/spec.yaml`). The pinned golangci-lint 2.11.4 installs from the module cache into a scratch `GOBIN` with `go install ...@v2.11.4` under `GOTOOLCHAIN=go1.26.11`.
A commit that depends on an uncommitted vendored contract is verified in a throwaway `git worktree` of the commit with the contract files copied in.

## 2026-12-02: plan and apply after the independent review

A mutation that makes apply wait for something that never comes hangs the test; run mutations with `go test -timeout 60s` so they fail fast instead of blocking the session.
The kubectl and helm stub only proves what it models: give it the behaviour of the real tool where a test depends on it (`delete`, `--ignore-not-found`, the Job a migration upgrade creates, Helm's release-name rules), or a probe can pass end to end that real Helm would refuse.
Validation that refuses a field is only useful before anything reads that field: a chart reference must be checked before `helm pull`, the chart digest before the fields derived from the chart.
Helm's archive loader drops the first path element and cleans the rest; reading a chart archive any other way reads other files than Helm deploys.
Checking the cluster through kubectl does not pin helm: HELM_KUBEAPISERVER and the other HELM_KUBE* variables override helm's kube context.
A resource name is no proof of ownership: before deleting what a chart created, check Helm's meta.helm.sh/release-name and release-namespace annotations, and leave anything running alone.
## 2026-12-02: Environment hand-over command

Regenerate the DP client with `go generate ./clients/platform-orchestrator-dp`;
command tests also need `make generate` for the ignored CP and IAM mocks. With a
`local-candidate` SOURCE.md, `TestDataPlaneContractMatchesRecordedSource` and
`make check-api-specs` fail until `DP_SPEC_PATH` names the candidate spec; that is
the intended fail-closed gate, not a bug.
A mutation that drops the only use of a variable fails compilation and proves
nothing about the test. Mutate to a compiling wrong value, e.g. `attest && false`.
The CLI's retrying transport repeats a POST without Idempotency-Key only after a
DNS error (never sent) or on 429 or any Retry-After answer, 503 included. A
repeated hand-over is safe: the Data Plane converges on Core's answer. Every other
unknown outcome is repeated by the operator, so the CLI must ask for it.

## 2026-12-02: Hand-over API polish

Take a candidate spec from a moving worktree with
`git show <commit>:openapi/spec.yaml` into a private temporary file and point
`DP_SPEC_PATH` at that copy: the working file may already differ from the pinned
commit. The `get` table printer fails on
a type without a `tableColumns` entry, so every new `get` needs one; a default
table output test catches a missing entry.

## 2026-12-04: final RC CLI verification

- Match CI's linter version before interpreting findings. Brew's golangci-lint 2.15.0 reported broad test-literal goconst findings; the repository pins 2.11.4. The pinned binary reports no issues after fixing the actual new findings, without changing lint policy or unrelated tests.
- A clean release-note candidate can intentionally precede generated API pin updates. CLI `c0dd174` cannot compile its already-present hand-over/plugin features against its old snapshots. Refresh independently from frozen source commits rather than copying another session's dirty generated files.
- Pipeline authoring has its own `clients/pipelines` contract. Refreshing only the large CP and DP clients leaves its state-guard enum stale; the final reviewer caught this, and the authoring snapshot was regenerated from public CP rc.3.
- Set Cobra `SilenceUsage` before input validation so invalid authority does not emit usage into machine-readable stdout. Wire tests with real generated clients cover exact JSON/headers and lost-response retry; domain authorization, persistence and Runner execution remain service-suite responsibilities.


## Actual preceding RC integration,2026-12-04

The DP v4.5.0-rc.5 public tag matches9f058eb exactly. An existing public tag establishes immutable source availability, separately from a still-running image/CLI publisher.

## 2026-12-04: Plugin Manager follow-ups

- Helm replaces an overridden `runtime.pluginSecretFiles` list in full. Preflight must use the effective list and require the chart's TLS mount and file names. An empty reviewed UI Secret name also replaces the chart default.
- The hosted CLI tests need a real Helm binary for argument validation. CI now pins the same Helm version and setup action as the chart repo.


## 2026-12-04: Service-user role inputs

- The parsed empty array remains distinguishable from omission in the generated HTTP body.


## 2026-12-06: Pipeline RC

- Run only the pipeline generator for a pipeline schema refresh. The broader CLI command tests also need their existing ignored mocks regenerated.
