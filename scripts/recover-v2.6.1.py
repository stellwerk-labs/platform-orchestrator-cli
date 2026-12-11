#!/usr/bin/env python3
"""Recover the one empty CLI v2.6.1 draft using a newly retained build."""

import argparse
import base64
from dataclasses import dataclass
import hashlib
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import sys
import tempfile


SCRIPTS = Path(__file__).resolve().parent
OPS = SCRIPTS.parent
REPOSITORY = "stellwerk-labs/platform-orchestrator-cli"
REPO_ID = 1295843659
VERSION = "2.6.1"
TAG = "v" + VERSION
SOURCE = "f9cae08fc02888b6f06baa6db4018f785c2be0a0"
ORIGINAL_RUN = 48740469961
DRAFT = 477851049
PREVIOUS_RELEASE = 476824422
PREVIOUS_INDEX = "sha256:6911c8cf127fface1a35826710f3199468b7cae2cc72d114e71aba2d290a35a5"
WORKFLOW = ".github/workflows/recover-v2.6.1.yaml"
WORKFLOW_REF = f"{REPOSITORY}/{WORKFLOW}@refs/heads/main"
REPO_API = "/repos/" + REPOSITORY
ISSUER = "https://token.actions.githubusercontent.com"
DETACHED_SIGN_FLAGS = ("--new-bundle-format=false", "--use-signing-config=false")
OIDC_PROVIDER = ("--oidc-provider", "github-actions")
SHA = re.compile(r"[0-9a-f]{40}")
DIGEST = re.compile(r"[0-9a-f]{64}")


@dataclass(frozen=True)
class Channel:
    repository: str
    repository_id: int
    path: str
    rendered: str
    head: str
    blob: str
    content_sha: str


CHANNELS = (
    Channel(repository="stellwerk-labs/homebrew-tap", repository_id=1294382484,
            path="Casks/octl.rb", rendered="homebrew/Casks/octl.rb",
            head="22054d33aaa77c678ce6ff4b376398a2d9361b61", blob="ac43d8da27d2857f949ed5de97c4d40a160650c7",
            content_sha="e78a191359e9d4a862883e3f5feb1e64298a367fe70e36d8585cf845643d9397"),
    Channel(repository="stellwerk-labs/scoop-bucket", repository_id=1294382491,
            path="octl.json", rendered="scoop/octl.json",
            head="ef1f56a78cfea1e0d026ba27b59f6f869ebd9204", blob="1ca424ef0bd924ccef2c720fc2faa33ff461818a",
            content_sha="4e207b0a276c747650fd3224ba82c8bb544533db05bd65b901380883d16cace0"),
)
ALIASES = ("2", "2.6", "latest")

metadata = runpy.run_path(str(SCRIPTS / "candidate-release-metadata.py"))
GitHub = metadata["GitHub"]
release_asset_names = metadata["release_asset_names"]


def require(condition, message):
    if not condition:
        raise ValueError(message)


def authority(github, *, workflow=WORKFLOW, after_run=ORIGINAL_RUN):
    workflow_ref = f"{REPOSITORY}/{workflow}@refs/heads/main"
    env = os.environ
    head = env.get("APPROVED_WORKFLOW_SHA", "")
    require(SHA.fullmatch(head) and head == env.get("GITHUB_SHA") == env.get("GITHUB_WORKFLOW_SHA")
            and head != SOURCE and env.get("GITHUB_ACTIONS") == "true"
            and env.get("GITHUB_EVENT_NAME") == "workflow_dispatch"
            and env.get("GITHUB_REF") == "refs/heads/main" and env.get("GITHUB_WORKFLOW_REF") == workflow_ref
            and env.get("GITHUB_REPOSITORY") == REPOSITORY and env.get("GITHUB_REPOSITORY_ID") == str(REPO_ID)
            and env.get("GITHUB_ACTOR_ID") == "17740199" and env.get("GITHUB_RUN_ATTEMPT") == "1",
            "requires the approved first recovery dispatch on CLI Main")
    run = int(env["GITHUB_RUN_ID"])
    require(run > after_run and subprocess.check_output(
        ["git", "-C", str(OPS), "rev-parse", "HEAD"], text=True).strip() == head,
        "recovery checkout does not match the approved workflow commit")
    main = github.request("GET", REPO_API + "/git/ref/heads/main")
    require(main["ref"] == "refs/heads/main" and main["object"]["sha"] == head
            and main["object"]["type"] == "commit", "public Main changed after recovery approval")
    require(github.request("GET", REPO_API + "/git/commits/" + head)["verification"]["verified"] is True,
            "recovery workflow Main commit must be verified by GitHub")
    ci = github.request("GET", REPO_API + "/actions/workflows/ci.yaml/runs"
                        f"?branch=main&event=push&head_sha={head}&per_page=2")
    require(ci["total_count"] == len(ci["workflow_runs"]) == 1, "normal recovery Main CI is not unique")
    ordinary = ci["workflow_runs"][0]
    require(ordinary["head_sha"] == head and ordinary["event"] == "push" and ordinary["head_branch"] == "main"
            and ordinary["run_attempt"] == 1 and ordinary["status"] == "completed"
            and ordinary["conclusion"] == "success", "normal recovery Main CI must pass before dispatch")
    result = github.request("GET", REPO_API + f"/actions/workflows/{Path(workflow).name}/runs"
                            "?branch=main&event=workflow_dispatch&per_page=2")
    rows = result["workflow_runs"]
    require(result["total_count"] == len(rows) == 1, "recovery dispatch is no longer unique")
    row = rows[0]
    require(row["id"] == run and row["run_attempt"] == 1 and row["event"] == "workflow_dispatch"
            and row["head_branch"] == "main" and row["head_sha"] == head and row["path"] == workflow
            and row["actor"]["id"] == 17740199 and row["head_repository"]["id"] == REPO_ID,
            "recovery run metadata does not match the approved producer")


def git_source(github, payload):
    def git(*args):
        return subprocess.check_output(["git", "-C", str(payload), *args], text=True).strip()
    require(git("rev-parse", "HEAD") == git("rev-parse", "--verify", "refs/tags/" + TAG) == SOURCE
            and git("cat-file", "-t", SOURCE) == "commit", "exact lightweight release tag and source required")
    require(github.source_ref(TAG) == (SOURCE, None), "public release tag changed")


def empty_draft(github, notes):
    record = github.request("GET", metadata["release_path"](DRAFT))
    metadata["validate_empty_draft"](TAG, record, notes, DRAFT, prerelease=False)
    require(record["published_at"] is None and record["target_commitish"] == "main"
            and record["author"]["login"] == "github-actions[bot]", "draft ownership changed")
    releases = github.request("GET", REPO_API + "/releases?per_page=100&page=1")
    require(len(releases) < 100 and [row["id"] for row in releases if row["tag_name"] == TAG] == [DRAFT],
            "expected the original numeric draft as the only release for this tag")
    latest = github.request("GET", REPO_API + "/releases/latest")
    require(latest["id"] == PREVIOUS_RELEASE and latest["tag_name"] == "v2.6.0", "GitHub latest changed")


def alias_digest(reader, alias):
    with reader.request("manifests", alias) as response:
        return response.headers.get("Docker-Content-Digest")


def image_baseline(reader):
    reader.require_unused_tag(VERSION)
    require(all(alias_digest(reader, alias) == PREVIOUS_INDEX for alias in ALIASES),
            "expected the approved OCI alias baseline")


def file_record(path):
    require(path.is_file() and not path.is_symlink() and path.stat().st_size > 0,
            "retained input is missing, empty or unsafe")
    with path.open("rb") as source:
        return {"size": path.stat().st_size, "sha256": hashlib.file_digest(source, "sha256").hexdigest()}


def qualified_files():
    import client_image
    unsigned, _ = release_asset_names(VERSION)
    return [*unsigned, "qualified-content/receipt.sha256", client_image.ARCHIVE.as_posix(),
            *(channel.rendered for channel in CHANNELS)]


def check_payload(dist, *, restore_layout):
    import client_image
    import client_oci
    import qualify_release as release
    import release_content
    source = dist / "release-content.json"
    receipt = client_oci.strict_json(source.read_bytes())
    release.recheck(dist, dist / "checksums.txt")
    client_image.recheck_archive(dist, receipt["image"])
    require(receipt["source"]["sourceSHA"] == SOURCE and receipt["source"]["workflowRef"] == WORKFLOW_REF
            and receipt["source"]["tag"] == TAG, "recovery producer differs from retained payload")
    with tempfile.TemporaryDirectory(prefix="cli-recovery-inspect-") as temporary:
        temporary = Path(temporary)
        if restore_layout:
            layout = dist / "qualified-content/image-layout"
            unpacked = temporary / "unpacked"
            release_content.unpack((dist / client_image.ARCHIVE).parent, unpacked,
                                   max_members=100000, max_bytes=client_image.MAX_ARCHIVE_BYTES)
            roots = list(unpacked.iterdir())
            require(len(roots) == 1 and roots[0].is_dir() and not layout.exists(), "invalid retained OCI archive")
            shutil.move(roots[0], layout)
        client_image.reinspect(dist, receipt, temporary / "inspection")
    return receipt


def verify_built_vcs(dist, producer):
    import client_oci
    import qualify_release as release
    binaries = {}
    for binary in (dist / "qualified-content/extracted").glob("*/*/octl*"):
        require(binary.name in {"octl", "octl.exe"} and binary.is_file(), "unexpected qualified executable")
        info = client_oci.strict_json(release.checked(["go", "version", "-m", "-json", str(binary)]))
        settings = {item["Key"]: item["Value"] for item in info["Settings"]}
        require(settings.get("vcs") == "git" and settings.get("vcs.revision") == SOURCE
                and settings.get("vcs.time") == producer["created"] and settings.get("vcs.modified") == "false",
                "shipping executable has different VCS build information")
        target = settings["GOOS"] + "/" + settings["GOARCH"]
        require(target not in binaries, "duplicate qualified executable target")
        binaries[target] = release.sha(binary)
    expected = {}
    for archive in release.archive_paths(dist):
        entry = client_oci.strict_json(Path(str(archive) + ".provenance.json").read_bytes())
        data = entry["predicate"]["buildDefinition"]["internalParameters"]
        expected[data["target"]] = data["binarySHA256"]
    require(len(binaries) == 5 and binaries == expected, "qualified VCS evidence differs from every archive")


def retain(dist, target):
    import qualify_release as release
    _, signed = release_asset_names(VERSION)
    require(not any((dist / (name + suffix)).exists() for name in signed for suffix in metadata["SIDECARS"]),
            "unsigned build already produced signatures")
    receipt = check_payload(dist, restore_layout=False)
    verify_built_vcs(dist, receipt["source"])
    target.mkdir()
    for name in qualified_files():
        source = dist / name
        file_record(source)
        destination = target / name
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, destination)
    manifest = {name: file_record(target / name) for name in qualified_files()}
    metadata["write_new_json"](target / "retained.json", manifest)
    print(f"manifest={release.sha(target / 'retained.json')}")


def verify_manifest(dist, expected):
    import client_oci
    require(DIGEST.fullmatch(expected) and file_record(dist / "retained.json")["sha256"] == expected,
            "retained manifest differs from the original build job output")
    manifest = client_oci.strict_json((dist / "retained.json").read_bytes())
    require(manifest == {name: file_record(dist / name) for name in qualified_files()},
            "retained file names, sizes or hashes differ from the build job output")


def retained(dist, expected):
    entries = list(dist.rglob("*"))
    require(all(not entry.is_symlink() for entry in entries), "retained artifact contains a symlink")
    actual = {entry.relative_to(dist).as_posix() for entry in entries if not entry.is_dir()}
    require(actual == {*qualified_files(), "retained.json"}, "retained artifact file set changed")
    verify_manifest(dist, expected)
    return check_payload(dist, restore_layout=True)


def channel_inputs(github, channel, dist):
    prefix = "/repos/" + channel.repository
    repo = github.request("GET", prefix)
    head = github.request("GET", prefix + "/git/ref/heads/main")
    entry = github.request("GET", f"{prefix}/contents/{channel.path}?ref=main")
    require(repo["id"] == channel.repository_id and repo["full_name"] == channel.repository and repo["private"] is False
            and repo["default_branch"] == "main" and repo["archived"] is False and repo["disabled"] is False
            and repo["permissions"]["push"] is True and head["object"]["sha"] == channel.head
            and entry["type"] == "file" and entry["path"] == channel.path and entry["sha"] == channel.blob
            and entry["encoding"] == "base64", "package channel moved or access is unavailable")
    old_bytes = base64.b64decode("".join(entry["content"].split()), validate=True)
    require(hashlib.sha256(old_bytes).hexdigest() == channel.content_sha, "package channel baseline bytes changed")
    content = (dist / channel.rendered).read_bytes()
    expected = old_bytes.replace(b"2.6.0", VERSION.encode())
    for target, ext in metadata["PLATFORMS"].items():
        name = f"platform-orchestrator-cli_{VERSION}_{target}.{ext}"
        checksum = file_record(dist / name)["sha256"].encode()
        if name.endswith(".zip") and channel.rendered.endswith(".json"):
            expected, count = re.subn(rb'("hash": ")[0-9a-f]{64}("\s*\})', rb'\g<1>' + checksum + rb'\2', expected)
            require(count == 1, "expected one Scoop archive and checksum")
        if name.endswith(".tar.gz") and channel.rendered.endswith(".rb"):
            expected, count = re.subn(rb'(sha256 ")[0-9a-f]{64}("\n\s*url "[^"\n]+_' + target.encode()
                                      + rb'\.tar\.gz")', rb'\g<1>' + checksum + rb'\2', expected)
            require(count == 1, "expected one Homebrew checksum for each archive")
    require(content == expected, "qualified channel manifest differs from the exact retained archives")
    return content


def update_channel(github, channel, dist):
    content = channel_inputs(github, channel, dist)
    operation = """mutation($input: CreateCommitOnBranchInput!) {
      createCommitOnBranch(input: $input) { commit { oid parents(first: 1) { nodes { oid } } } }
    }"""
    result = github.request("POST", "/graphql", {"query": operation, "variables": {"input": {
        "branch": {"repositoryNameWithOwner": channel.repository, "branchName": "main"},
        "expectedHeadOid": channel.head, "message": {"headline": "Update octl to 2.6.1"},
        "fileChanges": {"additions": [{"path": channel.path, "contents": base64.b64encode(content).decode()}]},
    }}})
    require("errors" not in result, "package channel commit failed; inspect before any continuation")
    commit = result["data"]["createCommitOnBranch"]["commit"]
    require(SHA.fullmatch(commit["oid"]) and commit["parents"]["nodes"] == [{"oid": channel.head}],
            "package channel commit was not based on the approved head")
    prefix = "/repos/" + channel.repository
    head = github.request("GET", prefix + "/git/ref/heads/main")
    entry = github.request("GET", f"{prefix}/contents/{channel.path}?ref=main")
    require(head["object"]["sha"] == commit["oid"] and entry["encoding"] == "base64"
            and base64.b64decode("".join(entry["content"].split()), validate=True) == content,
            "package channel readback differs from the retained manifest")
    print(f"Verified updated channel {channel.repository} at {commit['oid']}", flush=True)


def workflow_certificate_flags():
    return ["--certificate-github-workflow-sha", os.environ["GITHUB_WORKFLOW_SHA"],
            "--certificate-github-workflow-trigger", "workflow_dispatch"]


def sign(dist):
    import qualify_release as release

    _, names = release_asset_names(VERSION)
    test_certificate = ["--certificate-identity", "https://github.com/" + WORKFLOW_REF,
                        "--certificate-oidc-issuer", ISSUER, *workflow_certificate_flags()]
    for name in names:
        artifact = dist / name
        signature = artifact.with_name(name + ".sig")
        certificate = artifact.with_name(name + ".pem")
        require(not os.path.lexists(signature) and not os.path.lexists(certificate), "signature already exists")
        release.recheck(dist, artifact)
        print(f"Signing retained asset {name}", flush=True)
        # Detached release sidecars use the Rekor v1 lookup supported by existing clients.
        subprocess.run(["cosign", "sign-blob", "--yes", *OIDC_PROVIDER, *DETACHED_SIGN_FLAGS,
                        "--output-signature", str(signature), "--output-certificate", str(certificate),
                        str(artifact)], check=True, timeout=120)
        subprocess.run(["cosign", "verify-blob", "--certificate", str(certificate), "--signature", str(signature),
                        *test_certificate, str(artifact)], check=True, timeout=60)
        with tempfile.TemporaryDirectory(prefix="cli-recovery-signature-") as temporary:
            for path in (signature, certificate):
                file_record(path)
                shutil.copyfile(path, Path(temporary) / path.name)
            release.checked([str(release.ROOT / "scripts/scan-release-content.sh"), temporary, "jayonthenet"])
    manifest = dist / "signed-assets.json"
    metadata["write_new_json"](manifest, metadata["asset_inventory"](dist, VERSION))
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
        print(f"manifest={file_record(manifest)['sha256']}", file=output)


def finalize_draft(github, dist, payload, notes, inventory):
    path = metadata["release_path"](DRAFT)
    git_source(github, payload)
    empty_draft(github, notes)
    metadata["upload_exact_assets"](github, DRAFT, dist, inventory)
    metadata["validate_release_record"](TAG, github.request("GET", path), notes, DRAFT, "draft", inventory,
                                        prerelease=False)
    git_source(github, payload)
    github.request("PATCH", path, {"draft": False, "prerelease": False, "make_latest": "true"})
    metadata["validate_release_record"](TAG, github.request("GET", path), notes, DRAFT, "published", inventory,
                                        prerelease=False)
    require(github.request("GET", REPO_API + "/releases/latest")["id"] == DRAFT, "GitHub latest differs")


def publish(github, channels, reader, dist, payload, notes, *, certificate_identity=None):
    import client_image
    import client_oci
    import qualify_release as release
    git_source(github, payload)
    empty_draft(github, notes)
    image_baseline(reader)
    for channel in CHANNELS:
        channel_inputs(channels, channel, dist)
    manifest = dist / "signed-assets.json"
    require(file_record(manifest)["sha256"] == os.environ["SIGNED_MANIFEST"], "signed asset manifest changed")
    inventory = client_oci.strict_json(manifest.read_bytes())
    require(inventory == metadata["asset_inventory"](dist, VERSION), "signed asset changed before publication")
    # Use the maintained publisher for exact OCI objects, signed subjects and predicates.
    publisher = runpy.run_path(str(SCRIPTS / "publish-qualified-image.py"))
    report = publisher["main"](dist, promote_aliases=False, sign_flags=OIDC_PROVIDER,
                               verify_flags=workflow_certificate_flags(), certificate_identity=certificate_identity)
    immutable = client_image.IMAGE + "@" + report["index"]
    version = release.checked(["docker", "run", "--rm", "--platform", "linux/amd64", immutable,
                               "--version"], timeout=120).decode()
    created = release.identity()["created"]
    require(version.strip() == f"octl version github.com/{REPOSITORY} {VERSION} {SOURCE} {created}",
            "published native CLI smoke differs")
    finalize_draft(github, dist, payload, notes, inventory)
    layout = dist / "qualified-content/image-layout"
    _, _, descriptor = client_oci.publication_graph(layout, report)
    for alias in ALIASES:
        require(alias_digest(reader, alias) == PREVIOUS_INDEX, "OCI alias baseline changed before promotion")
        release.checked(["oras", "tag", immutable, alias])
        reader.wait("manifests", alias, descriptor, client_oci.blob(layout, descriptor))
    for channel in CHANNELS:
        update_channel(channels, channel, dist)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("check", "retain", "sign", "publish"))
    parser.add_argument("payload", type=Path)
    parser.add_argument("retained", type=Path)
    args = parser.parse_args()
    payload = args.payload.resolve()
    dist = args.retained.resolve()
    sys.path.insert(0, str(payload / "scripts"))
    import oci_publication
    github = GitHub(os.environ["GH_TOKEN"])
    authority(github)
    git_source(github, payload)
    notes = (payload / "docs/releases" / (TAG + ".md")).read_bytes().decode()
    os.environ.update(QUALIFY_SOURCE_SHA=SOURCE, QUALIFY_TAG=TAG, QUALIFY_VERSION=VERSION)
    if args.phase == "check":
        return
    if args.phase == "retain":
        retain(payload / "dist", dist)
        return
    reader = oci_publication.RegistryRead.ghcr("stellwerk-labs/octl")
    if args.phase == "sign":
        empty_draft(github, notes)
        image_baseline(reader)
        retained(dist, os.environ["RETAINED_MANIFEST"])
        channels = GitHub(os.environ.pop("GH_PAT"))
        for channel in CHANNELS:
            channel_inputs(channels, channel, dist)
        sign(dist)
        return
    verify_manifest(dist, os.environ["RETAINED_MANIFEST"])
    channels = GitHub(os.environ.pop("GH_PAT"))
    publish(github, channels, reader, dist, payload, notes)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, OSError, TypeError, subprocess.SubprocessError) as error:
        sys.exit(f"CLI recovery stopped ({type(error).__name__}): {error}")
