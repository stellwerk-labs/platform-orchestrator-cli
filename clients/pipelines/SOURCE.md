# Project pipeline API contract, signed candidate source

`spec.yaml` is byte-identical to the signed Core application commit below.
It is the input of the pinned official client generator.

- Repository: `stellwerk-labs/platform-orchestrator-cp`
- Commit: `3bffb006cc55b3a273a657825422ca8ceabe803b`
- Qualification: `signed-candidate`
- File: `openapi/pipelines.yaml`
- Git blob: `55379ab8e855af9bed799d650f2822f26fd456e0`
- File SHA-256: `28dc73686360a4a54596defd9f8fc84f69e40d374ee6bd58232d60a382eef017`

The contract includes built-in manifest validation, reviewed approval
selectors and phase-specific `curl` parameters. Verify the candidate
using `PIPELINES_SPEC_PATH` with `make check-api-specs` until the commit is
publicly available. Regenerate the client with `go generate ./clients/pipelines`.
