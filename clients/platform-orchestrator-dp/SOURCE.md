# Orchestrator Data Plane API contract, public source

`spec.yaml` is byte-identical to the immutable public source below, verified by
anonymous HTTP readback. It is the input of the existing pinned official client
generator. This records public source provenance, not a released client or server.

- Repository: `stellwerk-labs/platform-orchestrator-dp`
- Commit: `9f058ebf135ca590173402ea87186b28088c902f`
- Qualification: `public-source`
- File: `openapi/spec.yaml`
- Git blob: `29a1026b16375feb8e3a2af9eed6b801a3496e67`
- File SHA-256: `8f1084d17cfd691d720802acfddc287692d646a31b97b4335bff44052ae9bf8d`
- Public URL: `https://raw.githubusercontent.com/stellwerk-labs/platform-orchestrator-dp/9f058ebf135ca590173402ea87186b28088c902f/openapi/spec.yaml`

This is the contract of Data Plane `v4.5.0-rc.5`. To the previous public contract it adds the hand-over of an Environment to an agent Runner and its read, the retirement of job Runners in the Deployment settings with the list of Deployments that may still run on a job Runner, and the refusals they introduce. Source availability and generated client checks are separate from server/runtime qualification.

Regenerate through the existing repository toolchain. Normal source verification
fetches this public revision with every local source override unset. Do not
hand-edit the snapshot or generated client.
