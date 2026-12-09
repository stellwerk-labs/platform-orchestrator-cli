# Release inspection worklog

## 2026-10-12: OCI metadata and signer corrections

Changes follow [DECISIONS.md](DECISIONS.md): exact raw OCI JSON retention,
continued decoded-content scanning, recursive duplicate-key refusal, shared
producer/publisher inspection, and the verified explicit Cosign v2 pin. No
application/API, target architecture, release identity or publisher choreography
changes. No commit, push, image build, publication or signing was performed.

Verification used Go 1.26.2, `GOWORK=off`, `GOENV=off`, empty `GOFLAGS` and
`GOEXPERIMENT`, and `GOMAXPROCS=2`. Each command was bounded below five minutes.
The existing verified go-licenses v2.0.1 binary was on PATH; its module build
checksum was checked. Lint used exactly v2.11.4, GoReleaser exactly v2.18.1,
Gitleaks exactly 8.30.1 and the already cached digest-pinned Syft image.

Commands and results:

- `make generate`: PASS, no tracked generated-file changes.
- `make test`: PASS after normal clean-checkout prerequisites were supplied.
  The first attempt failed because ignored generated mocks and go-licenses on
  PATH were missing; no code or test requirement was weakened.
- `make lint`: PASS, zero issues at v2.11.4.
- `go test -count=1 ./scripts`: PASS; pinned lint on `./scripts`: zero issues.
- `python3 scripts/client_oci_test.py`: 14 PASS. Three new tests exercise exact
  index/manifest/config bytes, escaped private references, nested/escaped
  duplicate keys, both architecture fixtures and actual publisher reinspection.
  Seeded credentials fail both production scan and publisher reinspection.
- `python3 scripts/release_content_test.py`: 14 PASS (9.571s).
- `python3 scripts/qualify_release_test.py`: 10 PASS (4.542s), including actual
  cached pinned Syft against the real fixture binary, without network access.
- `python3 scripts/candidate-release_test.py`: 11 PASS.
- `python3 scripts/stable-release-preflight_test.py`: 4 PASS.
- `goreleaser check`: PASS, one configuration validated.
- In-memory mutation checks: four of four killed (duplicate-key refusal and
  exact index, manifest and config retention independently removed). No
  production source files were edited by the mutation harness.
- Official Cosign native binary checksum, `version --json`, `sign-blob --help`
  and `verify-blob --help`: PASS for the existing flag contract. No signing.

These are local control/fixture checks, not full multiarch artifact production,
hosted qualification, real keyless signing or public-consumer verification.
See [LEARNINGS.md](LEARNINGS.md) for the source of the corrected boundaries.

## 2026-10-17: generic client image export correction

Prepared an isolated source change for the Buildx invocation,
platform-selected ORAS copy, and narrowly pinned Distroless metadata scan.
Added real ORAS, byte-bound scanner, and subprocess-environment regressions,
and installed ORAS in the public CI test job. No client Go code, API inputs,
publisher semantics, tags, signing or publication were changed. Local test
results: complete OCI (15), content scanner (15), release qualification (11),
candidate release (11), and stable preflight (4) Python helper suites passed.
Python compilation and workflow YAML parsing passed. The preliminary PyYAML
check could not run because that optional module was absent; the available
`yq` parser passed without adding a dependency.

Standard gates also passed with `GOTOOLCHAIN=go1.26.2 GOWORK=off GOENV=off
GOFLAGS='' GOEXPERIMENT='' GOMAXPROCS=2`, the original PATH retained and
golangci-lint2.11.4 prefixed: `make generate` (no generated drift), `make test`
(74.7% total coverage), and `make lint` (zero issues). Each completed under
270seconds. No exact Go test count was collected for this run. Full helper
commands were `python3 scripts/client_oci_test.py`,
`python3 scripts/release_content_test.py`, `python3 scripts/qualify_release_test.py`,
`python3 scripts/candidate-release_test.py`, and
`python3 scripts/stable-release-preflight_test.py` with the pinned content tools
and Go toolchain. `git diff --check` passed.

Root reviewed all nine changed paths. Application/Go/API/generator inputs and
release publication semantics are unchanged. The metadata allowance fails
closed on absent, malformed or mismatched evidence. This is a local source
correction, not a shipping artifact, public contract consumer or release claim.

## 2026-10-31: read-only MCP implementation

Based on released CLI source 69f45b6b3c1e1fc745bfc05b7d36b8fb096eb609 in an
isolated private-remote checkout. Implemented eight typed read-only metadata
tools, bounded secure generated-client transport, shared configuration resolution,
stdio command lifecycle, stderr errors and usage documentation. SDK pin and
security boundaries are recorded in DECISIONS.md; hook/generator/lint findings
are in LEARNINGS.md. Validation includes real SDK in-memory and subprocess stdio
sessions, generated-client wire GET/scope checks, rejected arguments, secret
redaction, redirects, cancellation, payload/count limits and loopback token
requirements. Full CI-pinned checks and separate security review are recorded in
the external task evidence directory before the local signed commit. Only the verified private feature branch may be pushed; no public push or
publication is part of this iteration.

Final local validation uses Go1.26.10 and the CI-pinned golangci-lint2.11.4:
`make test` passed599tests; `make lint` passed0issues; `make build`, targeted
race tests, format/diff checks, deterministic tidy, API-spec checks and actual
multi-platform dependency notice collection passed. Release content and OCI
contract suites passed; final qualification suite evidence is kept externally.
The first full test attempt lacked the verified go-licenses PATH prerequisite;
the first qualification attempt lacked the exact pinned Syft Docker image. Both
prerequisites were restored without changing product code. Root review corrected
the Resource Type field count to inspect JSON Schema properties, with real wire
cases for one, two and absent properties. No public writes were performed.

Root source and independent security review accepted the implementation. Source
and built-binary govulncheck passed with no vulnerable imported packages or
symbols; the module-only x/crypto/openpgp finding is not reachable. Documentation
polish removed internal publication workflow language from product docs.

## 2026-11-01: CLI 2.3.0 release preparation

Finalize the MCP release notes and document stderr compatibility for startup
errors. The implementation remains byte-identical to the qualified MCP commit:
599 tests, race tests, pinned lint, release contracts, five target builds and
actual stdio API checks passed. Use the normal main publisher after PR checks,
then qualify the original public artifacts and distribution channels. No server
or provider change belongs to this CLI release.


## 2026-11-13: CLI 2.5.0 public release preparation

Consolidated managed encryption defaults, legacy key flags, permission rollout, terminal formatting and TLS policy in 2.5.0 notes; updated README and removed superseded draft. Updated CP public schema/client and CP/DP provenance, plus identical IAM schema's public verification revision. See DECISIONS.md and LEARNINGS.md. Existing generate and public API source checks, focused command/printer/module/TLS tests, root compile, 27 candidate/stable contracts and pinned golangci-lint 2.11.4 passed. No dependency or workflow change. Hosted release qualification remains pending.

## 2026-11-13: Qualified IAM successor in release guidance

Updated the coordinated upgrade prerequisite from IAM2.8.0 to2.8.1 after the
unsigned2.8.0 source producer was cancelled before image publication. This is a
release-note correction only; API snapshots, generated clients and behavior are
unchanged. The existing2.5.0 source qualification remains recorded separately.

## Native pipeline source export

Prepared the Native pipeline application source export. Public artifact publication and hosted qualification are separate release steps.

## 2026-11-25: Pipeline RC documentation

Prepared customer-facing RC availability and deployment-default guidance without
runtime, schema, dependency or version changes. Focused documentation checks cover
text, links, file hashes and applicable generator templates; the full functional
suite was not rerun because the qualified application code is unchanged.
See DECISIONS.md and LEARNINGS.md for scope and documentation maintenance guidance.

## 2026-12-01: Plugin installation as plan and apply

Added `octl plugin-manager plan` and `apply`. A first commit moved the inputs of registering a package and creating identities from command flags to arguments, with unchanged behaviour; the feature commit reuses those functions. Tests run the commands against the Plugin Manager and IAM fakes and against a kubectl and helm stub on PATH, with a sample chart that follows the plugin chart contract; released chart archives are read on request through `OCTL_TEST_PLUGIN_CHARTS`. The full test suite, the pinned golangci-lint 2.11.4 with Go 1.26.11, `go mod tidy` and the build passed. No dependency, API snapshot or workflow changed. Not run: a real cluster, a real Core and a real registry. See DECISIONS.md and LEARNINGS.md.

## 2026-12-02: Plugin packages with their plugin manifest

Four commits: a test-only refactor (sample charts built from replaced files), `register-package --plugin-manifest` with the new refusal hints, a lint fix for its byte comparison, then plan and apply carrying the chart's `files/plugin-manifest.json` and showing its licence trust. Every test was proven by a mutation of the production code that still compiled. The full test suite with `CP_SPEC_PATH`, the pinned golangci-lint 2.11.4 with Go 1.26.11, `make generate` (no drift beyond the contract), `go mod tidy` and the build passed; `TestPlanReadsReleasedPluginCharts` read a Progressive Rollouts 1.0.9 archive packaged by its own `ci/package-chart.sh` with a synthetic plugin manifest carrying the chart's real licence trust. The Control Plane contract `22ced44` is vendored as an uncommitted `local-candidate`. Not run: a real Core, cluster or registry. See DECISIONS.md and LEARNINGS.md.

## 2026-12-02: plan and apply after the independent review

Fixed what the independent review of `33f6cbb..39444cf` found, in separate commits: a structural one (registration-manifest names, Helm context flag first, split check lists), then cluster identity, foreign releases and unskippable checks, pinned chart archives with a verified copy for Helm and a Helm-like archive reader, strict parsing and validation, migration Job recovery, workload binding match, leaving a running plugin alone, key fingerprints, bounded tool calls, `--plan-out` mode, the two missing tests and the help texts. A second fresh review led to two more fixes, deleting only a finished migration Job of the release and keeping helm off HELM_KUBE*, and one cleanup commit. Every new test was proven by a compiling mutation of the production code. gofmt, the pinned golangci-lint 2.11.4 with Go 1.26.11, `make generate` (no drift beyond the contract), `go mod tidy`, the full suite with `CP_SPEC_PATH`, `check-api-specs` and the released Rollouts archive passed. See DECISIONS.md and LEARNINGS.md.
## 2026-12-02: Environment hand-over command

Added `octl environments hand-over-runner` for the Data Plane's irreversible
Environment hand-over from a job Runner to one Native Runner, with help text on
the empty-state and registration-binding checks, the README section and seven
HTTP fixture tests against the real generated client. Placement, flags, prompt and
unknown-outcome handling are in DECISIONS.md; generator and mutation notes are in
LEARNINGS.md. Every test was proven to fail on a compiling production mutation
(13 mutations). A fresh clean-code review found no must-fix; its corrections to
the blocker wording, the 500 case and test helpers were applied, and the shared
printer pre-run and test context copies are left for a structural follow-up.

Built against the unpublished DP contract (local commit `aef7015`), vendored and
regenerated locally but not committed. Validation with Go 1.26.11, `GOWORK=off`,
`GOENV=off`: `make generate` deterministic; `internal/command` and root tests
passed with `DP_SPEC_PATH` set (541 tests, 2 existing skips); pinned
golangci-lint v2.11.4 reported 0 issues; `make check-api-specs` passed with
`DP_SPEC_PATH`. No push, no PR, no remote operation: the repository is public.

## 2026-12-02: Hand-over API polish

Adapted `octl environments hand-over-runner` to the polished Data Plane contract
(local commit `d47063d`, spec taken with `git show`) and added
`octl get environment-hand-over` with a table definition. Decisions are in
DECISIONS.md. Ten HTTP fixture tests cover one behaviour each; 23 compiling
mutations each failed a test by assertion. A fresh clean-code review's must-fix
(the read's 404 wording) and should-fixes were applied. Validation with Go
1.26.11: `make generate` deterministic; `internal/command`, `internal/printer`
and root tests passed with `DP_SPEC_PATH` (605 tests, 3 existing skips); pinned
golangci-lint v2.11.4 reported 0 issues; tidy and gofmt clean;
`make check-api-specs` passed with `DP_SPEC_PATH`. The refreshed contract wiring
stays uncommitted. No push, no PR, no remote operation.

## 2026-12-04: local final RC CLI preparation

- Own branch `feat/cli-final-rc-20261204`, worktree `work/cli-final-rc-20261204`, base `c0dd174`. No public actions, Docker stacks, release-state writes or changes in Claude's train worktree. Parent authorized proceeding on the clean candidate while the preceding CLI tag remains pending.
- Added exact-subject pipeline approve/deny, cancellation and failed-step repair; durable pipeline/control reads; saved-Plan apply/replan with stable keys; builtin `ID@VERSION`; Data Plane-backed choices; explicit IAM binding revocation; job Runner retirement preview; accurate unknown-outcome help and `docs/pipeline-operations.md`.
- Generated the narrow retirement-preview client from immutable public CP supplementary spec. Independently refreshed large CP/DP and separate pipeline-authoring snapshots; all SOURCE identities/digests recorded. DP remains a local candidate, not claimed published.
- Clean-code planning and first-green reviews accepted the 6-concept design. Final independent review accepted behavior and found the stale authoring enum, repaired through normal generation. See `agents/DECISIONS.md` for authority/selector decisions and `agents/LEARNINGS.md` for toolchain and snapshot findings.
- Verification: format and diff whitespace clean; Makefile build; pinned CI golangci-lint v2.11.4 `make lint` 0 issues; touched-command and authoring tests with race, 33 root tests passed and 2 live-environment lifecycle tests skipped explicitly; new HTTP transport tests and modified identity diagnostics passed. `make check-api-specs` passed with explicit frozen `DP_SPEC_PATH`, and provenance rejection tests passed. CLI help smoke passed. Logs live in `claude/agents/final-rc-20261204/cli-*.log`.
- Remaining qualification: compare/merge the actual preceding CLI rc.2 tag once present, replace local DP qualification with anonymous immutable public readback once it exists, and run combined installed/native-site acceptance during the final RC qualification. No publication or installed-site proof is claimed here.

- Local commit sequence: `0341f3a` (`build(api): refresh frozen candidate contracts and pipeline tools`) records only the independent existing-client contract refresh. The following behavior commit records controls, selectors, operator commands, docs/tests, the narrow retirement client and these notes. Both require signed local history and neither is publication. The actual preceding CLI `v2.6.0-rc.2` tag reconciliation and DP anonymous public-consumer qualification remain required.


## Actual preceding RC integration,2026-12-04

2026-12-04 continuation: verified public signed CP/DP/Console/CLI tag objects and ancestry, merged actual preceding CLI cut53909c5. makegenerate produced no tracked drift. makecheck-api-specs with CP_SPEC_PATH,DP_SPEC_PATH,PIPELINES_SPEC_PATH removed passed against public immutable sources. Targeted command tests with race, provenance negatives, build and pinnedCI lint passed. No public/WX1 effects; no train checkout or sharedrelease state changes. Fresh integration review in progress.

Fresh independent first-green integration review approved the merge (4 concepts, no blockers). The3 provenance resolutions equal the signed predecessor tag; actual spec/client bytes and our features are retained. The DP snapshot now has public-source provenance with no local override.

## 2026-12-04: Plugin Manager follow-ups

- Added manifest presence and trust source to human-readable output. Plans can use externally supplied backend and UI TLS Secrets, with fresh unskippable preflight checks before apply writes. Recovery text distinguishes the first install from a failed upgrade. See `DECISIONS.md` and `LEARNINGS.md`.
- Focused plan/apply and read tests passed with both existing Drift and Rollouts chart archives, along with printer tests, local build, formatting and CI-pinned golangci-lint 2.11.4. The real Helm argument test passed with local Helm 4.3.2. The CLI CI workflow pins Helm 4.3.0.


## 2026-12-04: Service-user role inputs

- Updated command help and exercised actual request serialization for omitted, empty and explicit role lists. The focused service-user tests and CI-pinned golangci-lint 2.11.4 passed. See `DECISIONS.md` and `LEARNINGS.md`.


## 2026-12-06: Pipeline RC

- Updated only the pipeline client and provenance. The generated package, selected command tests and API byte checks passed. See `DECISIONS.md` and `LEARNINGS.md`.
