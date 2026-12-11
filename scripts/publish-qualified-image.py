#!/usr/bin/env python3
"""Publish only the locally qualified OCI index, then verify keyless evidence."""
import base64
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

import client_image
import oci_publication
import qualify_release as release


SLSA_PREDICATE_TYPE = "https://slsa.dev/provenance/v1"


def verify_attestation(reference, kind, predicate, certificate_identity, verify_flags=()):
    output = release.checked([
        "cosign", "verify-attestation", "--type", kind,
        "--certificate-identity", certificate_identity,
        "--certificate-oidc-issuer", "https://token.actions.githubusercontent.com", *verify_flags, reference,
    ])
    statements = []
    # Cosign emits JSON objects as a stream (not necessarily one JSON array).
    decoder, remaining = json.JSONDecoder(), output.decode().strip()
    while remaining:
        value, end = decoder.raw_decode(remaining)
        statements.extend(value if isinstance(value, list) else [value])
        remaining = remaining[end:].lstrip()
    expected_digest = reference.rsplit("@sha256:", 1)[1]
    for envelope in statements:
        statement = json.loads(base64.b64decode(envelope["payload"], validate=True))
        if (statement.get("predicate") == predicate and
                any(subject.get("digest", {}).get("sha256") == expected_digest
                    for subject in statement.get("subject", []))):
            return
    raise ValueError("verified attestation does not bind the qualified predicate and subject")


def main(dist=None, *, promote_aliases=True, sign_flags=(), verify_flags=(), certificate_identity=None):
    phase = "entrypoint"
    try:
        phase = "source-receipt"
        dist = Path(sys.argv[1] if dist is None else dist).resolve()
        if (os.environ.get("GITHUB_ACTIONS") != "true"
                or os.environ.get("GITHUB_REPOSITORY") != "stellwerk-labs/platform-orchestrator-cli"):
            raise ValueError("only the existing public CLI workflow may publish qualified images")
        phase = "receipt-recheck"
        receipt = client_image.verify_archive(dist)
        producer = receipt["source"]
        certificate_identity = certificate_identity or "https://github.com/" + producer["workflowRef"]
        if producer["repository"] != os.environ["GITHUB_REPOSITORY"]:
            raise ValueError("qualified image does not match the approved public repository")
        phase = "repository-visibility"
        if release.checked(["gh", "api", "repos/" + producer["repository"], "--jq", ".private"]).strip() != b"false":
            raise ValueError("public source repository must already exist")
        tag = producer["version"]
        if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", tag):
            raise ValueError("version cannot be represented as an immutable OCI tag")
        spec = importlib.util.spec_from_file_location("candidate", release.ROOT / "scripts/candidate-release.py")
        candidate = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(candidate)
        reference = client_image.IMAGE + ":" + tag
        with tempfile.TemporaryDirectory(prefix="client-image-publish-") as temporary:
            temporary = Path(temporary)
            phase = "image-reinspection"
            report = client_image.reinspect(dist, receipt, temporary / "inspection")
            layout = dist / receipt["image"]["layout"]
            phase = "destination-absence"
            candidate.assert_image_absent("stellwerk-labs/octl", tag)
            phase = "image-publication"
            oci_publication.push_graph(layout, report, reference,
                                       oci_publication.RegistryRead.ghcr("stellwerk-labs/octl"))
            immutable = client_image.IMAGE + "@" + report["index"]
            subjects = [immutable] + [client_image.IMAGE + "@" + value["manifest"] for value in report["payloads"].values()]
            for subject in subjects:
                phase = "image-signature"
                release.checked(["cosign", "sign", "--yes", *sign_flags, subject])
                phase = "image-signature-verification"
                release.checked(["cosign", "verify", "--certificate-identity", certificate_identity,
                                 "--certificate-oidc-issuer", "https://token.actions.githubusercontent.com", *verify_flags, subject])
            phase = "slsa-attestation"
            provenance = json.loads((dist / receipt["image"]["provenance"]).read_text())["predicate"]
            predicate_file = temporary / "producer.json"
            release.write_json(predicate_file, provenance)
            release.checked(["cosign", "attest", "--yes", *sign_flags, "--type", SLSA_PREDICATE_TYPE,
                             "--predicate", str(predicate_file), immutable])
            phase = "slsa-attestation-verification"
            verify_attestation(immutable, SLSA_PREDICATE_TYPE, provenance, certificate_identity, verify_flags)
            for arch, payload in report["payloads"].items():
                phase = "spdx-attestation"
                predicate_file = dist / ("octl-image-linux-" + arch + ".spdx.json")
                subject = client_image.IMAGE + "@" + payload["manifest"]
                release.checked(["cosign", "attest", "--yes", *sign_flags, "--type", "spdxjson", "--predicate", str(predicate_file), subject])
                phase = "spdx-attestation-verification"
                verify_attestation(subject, "spdxjson", json.loads(predicate_file.read_text()),
                                   certificate_identity, verify_flags)
            # Preserve the pre-existing stable-channel aliases only after the exact
            # immutable version, signatures and predicates have all been verified.
            if promote_aliases and "-" not in tag:
                major, minor, _ = tag.split(".")
                for alias in (major, major + "." + minor, "latest"):
                    phase = "stable-channel-alias"
                    release.checked(["oras", "tag", immutable, alias])
                    actual = json.loads(release.checked(["oras", "manifest", "fetch", "--descriptor", client_image.IMAGE + ":" + alias]))
                    if actual["digest"] != report["index"]:
                        raise ValueError("stable channel alias differs from qualified index")
            return report
    except Exception as error:
        category = type(error).__name__
        if isinstance(error, release.CheckedToolFailure):
            category = "checked-tool"
            tool = error.tool if error.tool in release.TOOLS else "other"
            code = error.returncode if type(error.returncode) is int and -4294967295 <= error.returncode <= 4294967295 else "invalid"
            detail = f" tool={tool} exit={code}"
        else:
            category = category if category in {"ValueError", "OSError", "KeyError", "TypeError", "SubprocessError"} else "unclassified"
            detail = ""
        print(f"qualified image publication failed phase={phase} category={category}{detail}; inspect receipts before any retry",
              file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
