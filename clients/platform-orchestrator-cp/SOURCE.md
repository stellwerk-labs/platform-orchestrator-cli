# Orchestrator Control Plane API contract, public source

`spec.yaml` is byte-identical to the immutable public source below, verified by
anonymous HTTP readback. It is the input of the existing pinned official client
generator. This records public source provenance, not a released client or server.

- Repository: `stellwerk-labs/platform-orchestrator-cp`
- Commit: `3c3207e1eb3bc87480be46d4f719f1997842e92f`
- Qualification: `public-source`
- File: `openapi/spec.yaml`
- Git blob: `0424d831c9e49865e8e0226037e3cc50b3b4ec12`
- File SHA-256: `924c80f81b886477e4469297c4a1ffb8c05a2bb6ea18977359b2fa4747afaf90`
- Public URL: `https://raw.githubusercontent.com/stellwerk-labs/platform-orchestrator-cp/3c3207e1eb3bc87480be46d4f719f1997842e92f/openapi/spec.yaml`

This is the contract of Control Plane `v4.2.0-rc.3`. To the previous public contract it adds the plugin manifest of a package (`PluginPackagePush.plugin_manifest`, `PluginPackage.has_plugin_manifest`, `PluginInstallationEntitlement.trust_source`) and the Data Plane's Environment custody hand-over (`PUT /orgs/{orgId}/environment-custody-handoffs/{handoffId}`). Client generation does not activate execution or establish a matching installed server.

Regenerate through the existing repository toolchain. Normal source verification
fetches this public revision with every local source override unset. Do not
hand-edit the snapshot or generated client.
