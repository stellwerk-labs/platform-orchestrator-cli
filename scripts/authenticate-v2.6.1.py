#!/usr/bin/env python3
"""Authenticate the exact retained v2.6.1 build and finish its original draft."""

import argparse
import base64
import os
from pathlib import Path
import runpy
import shutil
import ssl
import stat
import subprocess
import sys
import tempfile
import zipfile


SCRIPTS = Path(__file__).resolve().parent
recovery = runpy.run_path(str(SCRIPTS / "recover-v2.6.1.py"))
require = recovery["require"]
REPOSITORY = recovery["REPOSITORY"]
REPO_ID = recovery["REPO_ID"]
VERSION = recovery["VERSION"]
BUILDER_SHA = "bcaf112c53293bfb2e5abd5bfff8b48c04070067"
BUILDER_RUN = 48753036787
UNSIGNED_ARTIFACT = 16503728168
UNSIGNED_ZIP = {"size": 51760457, "sha256": "6ba2fbe71c4e707e4c35d9d25f497bc03de765c72e2c01cb37c482dbb8a58429"}
UNSIGNED_MANIFEST = "8ee577b0a299b0fce335fedc4b2734138e1d0817f92e24270ac28c3cf3f50458"
WORKFLOW = ".github/workflows/authenticate-v2.6.1.yaml"
CERTIFICATE_IDENTITY = f"https://github.com/{REPOSITORY}/{WORKFLOW}@refs/heads/main"
REKOR = "https://rekor.sigstore.dev"
BUNDLES = "authentication-bundles"
LEGACY_SHA = "064954c5d8c7e3b28188eee5b1727b31c411550bc5fefd41aa672d3c761d103a"


def read_builder(github):
    prefix = recovery["REPO_API"] + "/actions"
    attempt = f"{prefix}/runs/{BUILDER_RUN}/attempts/1"
    run = github.request("GET", attempt)
    require((run["id"], run["run_attempt"], run["head_sha"], run["workflow_id"], run["head_branch"],
             run["path"], run["event"], run["actor"]["id"], run["head_repository"]["id"],
             run["status"], run["conclusion"]) ==
            (BUILDER_RUN, 1, BUILDER_SHA, 449576666, "main", recovery["WORKFLOW"], "workflow_dispatch",
             17740199, REPO_ID, "completed", "failure"), "retained build run differs from the original first attempt")
    jobs = {job["id"]: job for job in github.request("GET", attempt + "/jobs")["jobs"]}
    require(set(jobs) == {149873360081, 149876066302} and jobs[149873360081]["conclusion"] == "success"
            and jobs[149876066302]["conclusion"] == "failure", "retained build jobs differ")
    failed = {step["number"]: step["conclusion"] for step in jobs[149876066302]["steps"]}
    require(all(failed[number] == result for number, result in
                ((9, "failure"), (10, "skipped"), (11, "skipped"), (12, "skipped"))),
            "earlier publisher advanced past the recorded signing failure")
    artifact = github.request("GET", f"{prefix}/artifacts/{UNSIGNED_ARTIFACT}")
    require((artifact["id"], artifact["name"], artifact["size_in_bytes"], artifact["digest"], artifact["expired"]) ==
            (UNSIGNED_ARTIFACT, f"cli-v2.6.1-unsigned-{BUILDER_RUN}-1", UNSIGNED_ZIP["size"],
             "sha256:" + UNSIGNED_ZIP["sha256"], False)
            and artifact["workflow_run"] == {"id": BUILDER_RUN, "repository_id": REPO_ID,
                                             "head_repository_id": REPO_ID, "head_branch": "main",
                                             "head_sha": BUILDER_SHA}, "unsigned Actions artifact identity differs")


def extract_original(archive, dist):
    require(recovery["file_record"](archive) == UNSIGNED_ZIP, "unsigned Actions ZIP bytes changed")
    expected = {*recovery["qualified_files"](), "retained.json"}
    with zipfile.ZipFile(archive) as source:
        members = source.infolist()
        require(len(members) == len(expected) and {member.filename for member in members} == expected
                and all(not member.is_dir() and stat.S_IFMT(member.external_attr >> 16) in (0, stat.S_IFREG)
                        for member in members), "unsafe or unexpected unsigned ZIP members")
        dist.mkdir()
        for member in members:
            path = dist / member.filename
            path.parent.mkdir(parents=True, exist_ok=True)
            with source.open(member) as original, path.open("xb") as output:
                shutil.copyfileobj(original, output)


def builder_context():
    os.environ.update(QUALIFY_REPOSITORY=REPOSITORY, QUALIFY_WORKFLOW_REF=recovery["WORKFLOW_REF"],
                      QUALIFY_WORKFLOW_SHA=BUILDER_SHA, QUALIFY_RUN_ID=str(BUILDER_RUN), QUALIFY_RUN_ATTEMPT="1",
                      QUALIFY_VERSION=VERSION, QUALIFY_TAG=recovery["TAG"], QUALIFY_SOURCE_SHA=recovery["SOURCE"])


def certificate_flags():
    return ["--certificate-identity", CERTIFICATE_IDENTITY, "--certificate-oidc-issuer", recovery["ISSUER"],
            *recovery["workflow_certificate_flags"]()]


def legacy_sidecars(bundle, asset):
    import client_oci

    value = client_oci.strict_json(bundle.read_bytes())
    verification = value["verificationMaterial"]
    message = value["messageSignature"]
    digest = message["messageDigest"]
    logs = verification["tlogEntries"]
    timestamps = verification["timestampVerificationData"]["rfc3161Timestamps"]
    require(value["mediaType"] == "application/vnd.dev.sigstore.bundle.v0.3+json"
            and digest["algorithm"] == "SHA2_256"
            and base64.b64decode(digest["digest"], validate=True).hex() == recovery["file_record"](asset)["sha256"]
            and len(logs) == 1 and logs[0]["kindVersion"] == {"kind": "hashedrekord", "version": "0.0.1"}
            and logs[0]["inclusionProof"]["checkpoint"]["envelope"]
            and logs[0]["inclusionPromise"]["signedEntryTimestamp"]
            and len(timestamps) == 1 and timestamps[0]["signedTimestamp"],
            "bundle must bind the exact release bytes, Rekor v1 inclusion and one signed timestamp")
    signature = base64.b64encode(base64.b64decode(message["signature"], validate=True))
    certificate = base64.b64decode(verification["certificate"]["rawBytes"], validate=True)
    require(signature and certificate, "detached signature or certificate is empty")
    return signature, base64.b64encode(ssl.DER_cert_to_PEM_cert(certificate).encode("ascii"))


def verify_bundle(bundle, asset):
    subprocess.run(["cosign", "verify-blob", "--bundle", str(bundle), "--use-signed-timestamps",
                    *certificate_flags(), str(asset)], check=True, timeout=60)


def verify_detached(reader, asset):
    subprocess.run([reader, "verify-blob", "--certificate", str(asset) + ".pem",
                    "--signature", str(asset) + ".sig", "--rekor-url", REKOR,
                    *certificate_flags(), str(asset)], check=True, timeout=60)


def check_signing_config(path):
    import client_oci

    config = client_oci.strict_json(path.read_bytes())
    for name, endpoint in (("caUrls", "https://fulcio.sigstore.dev"), ("rekorTlogUrls", REKOR),
                           ("tsaUrls", "https://timestamp.sigstore.dev/api/v1/timestamp")):
        services = config[name]
        require(len(services) == 1 and services[0]["url"] == endpoint and services[0]["majorApiVersion"] == 1,
                "authenticated signing configuration changed the approved service")


def sign(dist):
    import qualify_release as release

    config = dist / "authentication-config.json"
    subprocess.run(["cosign", "signing-config", "create", "--with-default-services", "--out", str(config)],
                   check=True, timeout=60)
    check_signing_config(config)
    bundles = dist / BUNDLES
    bundles.mkdir()
    _, subjects = recovery["release_asset_names"](VERSION)
    for name in subjects:
        asset = dist / name
        bundle = bundles / (name + ".sigstore.json")
        release.recheck(dist, asset)
        print(f"Authenticating retained asset {name}", flush=True)
        subprocess.run(["cosign", "sign-blob", "--yes", *recovery["OIDC_PROVIDER"], "--bundle", str(bundle),
                        "--signing-config", str(config), str(asset)], check=True, timeout=120)
        verify_bundle(bundle, asset)
        with tempfile.TemporaryDirectory(prefix="cli-v2.6.1-authentication-") as scan:
            shutil.copyfile(bundle, Path(scan) / bundle.name)
            for suffix, value in zip(recovery["metadata"]["SIDECARS"], legacy_sidecars(bundle, asset), strict=True):
                sidecar = asset.with_name(name + suffix)
                with sidecar.open("xb") as output:
                    output.write(value)
                shutil.copyfile(sidecar, Path(scan) / sidecar.name)
            release.checked([str(release.ROOT / "scripts/scan-release-content.sh"), scan, "jayonthenet"])
        verify_detached("cosign", asset)
    manifest = dist / "signed-assets.json"
    recovery["metadata"]["write_new_json"](manifest, recovery["metadata"]["asset_inventory"](dist, VERSION))
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
        print(f"manifest={recovery['file_record'](manifest)['sha256']}", file=output)


def check_bundles(dist, *, reader=None):
    check_signing_config(dist / "authentication-config.json")
    _, subjects = recovery["release_asset_names"](VERSION)
    bundles = dist / BUNDLES
    require({entry.name for entry in bundles.iterdir()} == {name + ".sigstore.json" for name in subjects},
            "exact authentication bundle set required")
    for name in subjects:
        asset = dist / name
        bundle = bundles / (name + ".sigstore.json")
        recovery["file_record"](bundle)
        for suffix, value in zip(recovery["metadata"]["SIDECARS"], legacy_sidecars(bundle, asset), strict=True):
            require(asset.with_name(name + suffix).read_bytes() == value, "detached sidecar differs from recorded bundle")
        if reader is None:
            verify_bundle(bundle, asset)
        else:
            verify_detached(reader, asset)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("sign", "legacy", "publish"))
    parser.add_argument("payload", type=Path)
    parser.add_argument("retained", type=Path)
    parser.add_argument("--legacy-reader", type=Path)
    args = parser.parse_args()
    payload, dist = args.payload.resolve(), args.retained.resolve()
    sys.path.insert(0, str(payload / "scripts"))
    import oci_publication

    github = recovery["GitHub"](os.environ["GH_TOKEN"])
    recovery["authority"](github, workflow=WORKFLOW, after_run=BUILDER_RUN)
    recovery["git_source"](github, payload)
    builder_context()
    if args.phase == "legacy":
        require(args.legacy_reader is not None
                and recovery["file_record"](args.legacy_reader)["sha256"] == LEGACY_SHA,
                "exact historical detached verifier required")
        recovery["verify_manifest"](dist, UNSIGNED_MANIFEST)
        signed = recovery["file_record"](dist / "signed-assets.json")
        require(signed["sha256"] == os.environ["SIGNED_MANIFEST"], "signed asset manifest changed")
        os.environ.pop("GH_TOKEN")
        check_bundles(dist, reader=str(args.legacy_reader.resolve()))
        return

    read_builder(github)
    reader = oci_publication.RegistryRead.ghcr("stellwerk-labs/octl")
    if args.phase == "sign":
        recovery["image_baseline"](reader)
        with tempfile.TemporaryDirectory(prefix="cli-v2.6.1-original-") as temporary:
            archive = Path(temporary) / "unsigned.zip"
            with archive.open("xb") as output:
                subprocess.run(["gh", "api", "--method", "GET",
                                f"repos/{REPOSITORY}/actions/artifacts/{UNSIGNED_ARTIFACT}/zip"],
                               stdout=output, check=True, timeout=120)
            extract_original(archive, dist)
        recovery["retained"](dist, UNSIGNED_MANIFEST)
        # Keep the repository credential out of the signing subprocess environment.
        os.environ.pop("GH_TOKEN")
        sign(dist)
        return

    recovery["verify_manifest"](dist, UNSIGNED_MANIFEST)
    recovery["check_payload"](dist, restore_layout=True)
    check_bundles(dist)
    notes = (payload / "docs/releases/v2.6.1.md").read_bytes().decode()
    channels = recovery["GitHub"](os.environ.pop("GH_PAT"))
    recovery["publish"](github, channels, reader, dist, payload, notes, certificate_identity=CERTIFICATE_IDENTITY)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, TypeError, subprocess.SubprocessError, zipfile.BadZipFile) as error:
        sys.exit(f"CLI authentication stopped ({type(error).__name__}): {error}")
