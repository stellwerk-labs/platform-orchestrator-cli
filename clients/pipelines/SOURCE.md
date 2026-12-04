# Project pipeline API contract, public source

`spec.yaml` is byte-identical to the immutable public source below, verified by
anonymous HTTP readback. It is the input of the existing pinned official client
generator. This records public source provenance, not a released client or server.

- Repository: `stellwerk-labs/platform-orchestrator-cp`
- Commit: `3c3207e1eb3bc87480be46d4f719f1997842e92f`
- Qualification: `public-source`
- File: `openapi/pipelines.yaml`
- Git blob: `775ccc30516c40f9a5a2490e58289e282a023ade`
- File SHA-256: `633c836f50e3b348a79fa3e1be76ac2d798ab4160fede99e69f99f0bf3ddc565`
- Public URL: `https://raw.githubusercontent.com/stellwerk-labs/platform-orchestrator-cp/3c3207e1eb3bc87480be46d4f719f1997842e92f/openapi/pipelines.yaml`

This is Core's separate canonical pipeline authoring, publication, directional defaults and environment eligibility contract at Control Plane `v4.2.0-rc.3`. To the previous public contract it adds the tool `state-guard`.

Regenerate through the existing repository toolchain. Normal source verification
fetches this public revision with every local source override unset. Do not
hand-edit the snapshot or generated client.
