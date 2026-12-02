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
