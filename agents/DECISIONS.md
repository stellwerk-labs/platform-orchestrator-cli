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

## 2026-12-01: Plugin installation as plan and apply

`plugin-manager plan` and `apply` chain the documented installation of a plugin chart: register, install, identities, the two Helm phases, activate.

- kubectl and helm run as external programs behind one function (`runTool`). No client-go, no Helm SDK and no new module: the operator's own tools bring the cluster access, and the CLI stays small.
- The plan records the kube context and apply passes it to every call. A plan must not act on the context the shell has selected when it is applied.
- A chart is read from its archive in Go; helm only pulls an OCI reference. `helm show` cannot read `files/registration-manifest.json`, which the plan must verify and apply registers.
- The plan file goes to `--plan-out`. `--out` already is the output format of every `plugin-manager` command.
- apply decides on the checks it runs itself, not on the recorded ones, so a fixed problem needs no new plan. `--skip-check` accepts a failure by name.
- A step is skipped on the state it finds: Core for package, installation, identities and activation; for the Helm phases the deployed release's chart and user values. Nothing is kept locally besides the site values.
- An empty admission checker in the plan means "reuse what Core records when the plan is applied". Only when Core records none either is it the first plugin: apply stops before the identities, or creates the checker on request and writes its one-time token to a new file of mode 0600, never to the terminal.
- The licence request is always JSON, because it is forwarded as it is.

## 2026-12-02: Plugin packages with their plugin manifest

Core can keep a package's plugin manifest (`plugin-manifest.json`, the file whose SHA-256 names the package) and verify the plugin's licences against the licence trust in it once the installation is active (Control Plane `22ced44`, unpublished).

- `register-package --plugin-manifest` sends the file's exact bytes; `--manifest-sha256` then defaults to their SHA-256, and a differing one is refused before Core is asked. One of the two flags is required (`MarkFlagsOneRequired`). Without the new flag the request is unchanged.
- The plan carries the plugin manifest by its SHA-256 (`plugin.manifestSHA256`, already there) and `plugin.hasPluginManifest`, not by its bytes. apply reads the file from the chart again; the contract check (file SHA-256 = `runtime.package.manifestSHA256`) and the chart check (that digest and the presence = the plan's) make it the reviewed file. Reasons: the registration manifest and the Helm chart already travel by chart reference, the plan stays readable (no base64 blob of up to 256 KiB), and the SHA-256 is how Core and the runtime identify the file anyway. With `--skip-check chart` apply follows the chart, and Core still refuses bytes whose SHA-256 is not the registered digest.
- The plan shows the licence trust under `licenceTrust`: `source` in the words of Core's installation read (`package` or `operator_file`), the trust class, per issuer the plugin IDs and the key IDs with their validity as RFC 3339 (no `validUntil`: no end). octl verifies no signature and interprets no key; Core is the verifier. apply never reads this summary.
- The plan schema stays at version 1: plan and apply are unreleased (no tag contains `08cc5c7`).
- apply skips registration only while Core has the package with its plugin manifest, or the chart ships none; otherwise it pushes again, which adds the plugin manifest to a package registered without one.
- apply's step order already fits package trust: it ends after the activation and only then prints the licence request. The help of apply and import-entitlements says to import licences of such a plugin after the activation.
- The new contract is vendored as a `local-candidate` and left uncommitted, so that the commits are correct once the Control Plane is published; they build only against it.

## 2026-12-02: plan and apply after the independent review

The bar: the operator runs apply with cluster-admin rights on production and reviews only the plan file. apply does exactly what the plan says, on the cluster it was planned for, and nothing outside the plugin's own release.

- Identity first. The plan records the UID of the cluster's kube-system namespace (`clusterUid`); apply reads it in the plan's context and refuses another UID before anything else. This replaced the check that the kubeconfig has a context of that name, which also split context names on white space.
- The chart is an archive, pinned by its SHA-256 (`chart.sha256`): plan refuses directories, apply reads the archive once, refuses another digest before the validation and hands every Helm call a private copy of the verified bytes, also for OCI references. A reference plan would not record (an OCI tag, a relative path) is refused before anything is pulled. The `chart` check is gone: the digest refusal replaces it.
- One `validate()` runs in plan before writing and in apply after reading; apply parses the plan strictly. It holds release (DNS-1035 label of at most 45 characters, so `<release>-runtime-migration` fits 63), namespace, admission checker, the DNS names of Secrets and issuers, the fields derived from the chart, release and namespace, and refuses site values that set what apply sets or plan derives from (`pluginOwnedValues`). Editing release or namespace means planning again.
- Checks that cannot be skipped: `release` (no release of another chart under the release name; `helm list --all`, the chart name is the listed chart minus a SemVer suffix) and `installation`. apply no longer lists the `plugin-manager` check, which could not fail there. Unskippable concerns that are not site state are hard refusals instead of checks: cluster identity, chart digest, validation.
- The migration Job is read before the migration phase: failed, of other values or missing means the phase runs again, an existing Job is deleted first (the plan's own, by exact name, in the plan's namespace). apply polls until Complete or Failed (Go loop, 5 s, 15 min), since `kubectl wait` cannot wait for either condition.
- An active installation is left alone: no-op while the release runs the plan's chart and values, otherwise a refusal. Upgrades and configuration changes of a running plugin are Helm's, as the operations guide says.
- An IAM workload binding is reused only for the same issuer, namespace, ServiceAccount and audience.
- Every kubectl and helm call without its own bound is cut off after two minutes; Helm phases get ten, the rollout eleven. `pluginToolTimeout` is a variable so a test can shorten it.
- The licence trust summary shows the SHA-256 of each public key in DER, the fingerprint `openssl pkey -pubin -outform DER | sha256sum` prints.
- Plan schema stays at version 1 (still unreleased); added fields: `clusterUid`, `chart.sha256`, `licenceTrust.issuers[].keys[].publicKeySHA256`; the `chart` check is no longer recorded, a `release` check is.
- Not changed, as agreed: child processes inherit octl's environment, `PO_IAM_API_URL`, the orphaned checker principal after a lost IAM answer (documented in the help of apply). One exception: `HELM_KUBE*` is dropped for every tool call, since helm would let it override the plan's kube context and so the verified cluster.
- After a second review: the migration Job is deleted only when Helm's annotations name the plan's release and namespace and the Job completed or failed (foreground cascade); a running or foreign Job refuses the run, and the release check refuses a release in a pending state or being uninstalled.
- Declined from that review, with reasons: refusing an installed (not active) installation whose release runs other values (it serves nothing, and rerunning the phases is how apply continues after a failure); `O_EXCL` for `--values-out` (every rerun rewrites the site values); an ambiguity refusal for two installations of one plugin (Core allows one). Open, needs a decision: "the release runs the plan's chart" is judged by chart name and version, since Helm records no chart digest; a rebuilt archive of the same name and version counts as deployed.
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

## 2026-12-04: final RC native pipeline operations

- Preserve `--pipeline-version PUBLISHED_UUID` and add `BUILTIN_ID@VERSION`, for example `default@1`. The Data Plane owns eligibility and policy; the CLI only validates selector syntax. Published UUIDs never take `@VERSION`, so publication retirement/identity checks stay in place.
- Mutations require caller-owned `--request-key`. Approval/denial require the exact reviewed subject; repair requires the observed failed step and revision. Never fetch and approve the latest subject automatically. Pending control receipts are not completion or stopped effects; explicit receipt reads preserve uncertainty.
- Reads stay under `octl get`; controls and Plan actions stay under `octl deployments`. `get pipeline-choices` uses the Data Plane catalogue instead of Core's publication-only choices.
- Revoke workload bindings explicitly by binding UUID. Purge does not revoke automatically and the principal remains. Expose the retirement inventory read only through the existing supplementary Core contract.
- Start from immutable clean candidate `c0dd174` while the preceding train finishes. Independently regenerate CP and pipeline authoring contracts from public CP `3c3207e`; DP contract is frozen local candidate `9f058eb`, explicitly requiring `DP_SPEC_PATH` until public qualification. Compare/merge the actual CLI rc.2 tag when it exists, without rewriting history or touching the train checkout.


## Actual preceding RC integration,2026-12-04

Integrate the signed preceding CLI v2.6.0-rc.2 tag at53909c5 with a normal merge, retaining existing history. Resolve only3 SOURCE.md conflicts to the published tag; spec and generated-client bytes are already identical. Keep the platform-settings client/checker extension.

## 2026-12-04: Plugin Manager follow-ups

- Omitting `--plugin-ca-issuer` uses the chart's backend TLS Secret. An explicitly empty `--ui-issuer=` uses the UI Gateway's TLS Secret. Omission of the UI flag still discovers the issuer of the Console certificate when the chart runs its own Gateway.
- Preflight reads Secret names from the pinned chart and reviewed site values. External TLS Secret failures block apply even with `--skip-check`. Both backend and UI retain HTTPS, and Core still verifies the plugin backend against its configured CA.
- Show manifest presence in the package table and the reported licence trust source in the installation status. Helm recovery advice follows the recorded operation, with uninstall guidance for an interrupted first install without a good revision.


## 2026-12-04: Service-user role inputs

- Explain the IAM default in service-user help and recommend specific roles and scopes.


## 2026-12-06: Pipeline RC

- Match the signed Core application schema byte for byte and use the explicit local source override until the exact commit is public.
