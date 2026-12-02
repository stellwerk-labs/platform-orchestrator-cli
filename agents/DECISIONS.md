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
