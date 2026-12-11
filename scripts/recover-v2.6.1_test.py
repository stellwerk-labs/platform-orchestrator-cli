#!/usr/bin/env python3
"""Exercise the v2.6.1 publication boundary against a loopback release service."""

import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import unittest
from urllib.parse import parse_qs, urlsplit


spec = importlib.util.spec_from_file_location("cli_recovery", Path(__file__).with_name("recover-v2.6.1.py"))
recovery = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = recovery
spec.loader.exec_module(recovery)


class ReleaseHandler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def reply(self, body, status=200):
        raw = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        state = self.server.state
        draft = state["draft"]
        endpoint = self.path.removeprefix(recovery.REPO_API)
        if endpoint == "/git/ref/tags/v2.6.1":
            return self.reply({"ref": "refs/tags/v2.6.1", "object": {"type": "commit", "sha": state["source"]}})
        if endpoint == f"/releases/{recovery.DRAFT}":
            return self.reply(draft)
        if endpoint == "/releases?per_page=100&page=1":
            return self.reply([draft])
        if endpoint == "/releases/latest":
            return self.reply(state["latest"])
        return self.reply({}, 404)

    def do_POST(self):
        state = self.server.state
        state["writes"].append(self.path)
        body = self.rfile.read(int(self.headers["Content-Length"]))
        url = urlsplit(self.path)
        if url.path != f"{recovery.REPO_API}/releases/{recovery.DRAFT}/assets":
            return self.reply({}, 404)
        assets = state["draft"]["assets"]
        if state.get("fail_upload") and assets:
            return self.reply({}, 500)
        name, = parse_qs(url.query)["name"]
        if any(asset["name"] == name for asset in assets):
            return self.reply({}, 422)
        asset = {"name": name, "id": len(assets) + 1, "size": len(body), "state": "uploaded",
                 "digest": "sha256:" + hashlib.sha256(body).hexdigest()}
        assets.append(asset)
        return self.reply(asset, 201)

    def do_PATCH(self):
        state = self.server.state
        state["writes"].append(self.path)
        updates = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if (self.path != f"{recovery.REPO_API}/releases/{recovery.DRAFT}"
                or updates != {"draft": False, "prerelease": False, "make_latest": "true"}
                or len(state["draft"]["assets"]) != 47):
            return self.reply({}, 422)
        state["draft"]["draft"] = False
        state["draft"]["published_at"] = "2026-12-11T12:00:00Z"
        state["latest"] = state["draft"]
        return self.reply(state["draft"])


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="cli-v261-recovery-")
        self.addCleanup(temp.cleanup)
        self.payload = Path(temp.name)
        self.notes = "# Reviewed v2.6.1 notes\n"
        self.git("init", "-q")
        self.git("-c", "user.name=Release Fixture", "-c", "user.email=fixture@example.invalid",
                 "commit", "-qm", "fixture", "--allow-empty")
        source = self.git("rev-parse", "HEAD")
        self.git("tag", recovery.TAG)
        self.addCleanup(setattr, recovery, "SOURCE", recovery.SOURCE)
        recovery.SOURCE = source
        draft = {"id": recovery.DRAFT, "tag_name": recovery.TAG, "name": recovery.TAG, "body": self.notes,
                 "draft": True, "prerelease": False, "target_commitish": "main", "published_at": None,
                 "author": {"login": "github-actions[bot]"}, "assets": []}
        self.state = {"draft": draft, "latest": {"id": recovery.PREVIOUS_RELEASE, "tag_name": "v2.6.0"},
                      "writes": [], "source": source}
        server = ThreadingHTTPServer(("127.0.0.1", 0), ReleaseHandler)
        server.state = self.state
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        origin = f"http://127.0.0.1:{server.server_port}"
        self.github = recovery.GitHub("fixture", origin, origin)
        self.dist = self.payload / "dist"
        self.dist.mkdir()
        for name in recovery.metadata["expected_asset_names"](recovery.VERSION):
            (self.dist / name).write_bytes(("fixture asset: " + name).encode())
        self.inventory = recovery.metadata["asset_inventory"](self.dist, recovery.VERSION)

    def git(self, *args):
        return subprocess.check_output(["git", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
                                        "-C", str(self.payload), *args], text=True).strip()

    def publish(self):
        recovery.finalize_draft(self.github, self.dist, self.payload, self.notes, self.inventory)

    def test_exact_numeric_draft_receives_47_files_then_one_patch(self):
        self.publish()
        self.assertEqual(len(self.state["writes"]), 48)
        self.assertEqual(self.state["latest"]["id"], recovery.DRAFT)
        self.assertFalse(self.state["draft"]["draft"])
        with self.assertRaisesRegex(ValueError, "publication phase"):
            self.publish()
        self.assertEqual(len(self.state["writes"]), 48)

    def test_moved_tag_and_nonempty_draft_refuse_before_a_write(self):
        claimed = self.state["source"]
        self.state["source"] = "f" * 40
        with self.assertRaisesRegex(ValueError, "public release tag changed"):
            self.publish()
        self.state["source"] = claimed
        self.state["draft"]["assets"].append({"name": "existing"})
        with self.assertRaisesRegex(ValueError, "already has assets"):
            self.publish()
        self.assertEqual(self.state["writes"], [])

    def test_duplicate_release_id_refuses_before_a_write(self):
        self.state["draft"]["id"] += 1
        with self.assertRaisesRegex(ValueError, "identity differs"):
            self.publish()
        self.assertEqual(self.state["writes"], [])

    def test_interrupted_upload_is_not_replayed(self):
        self.state["fail_upload"] = True
        with self.assertRaisesRegex(ValueError, "release request failed"):
            self.publish()
        self.assertEqual(len(self.state["writes"]), 2)
        self.assertEqual(len(self.state["draft"]["assets"]), 1)
        self.assertTrue(self.state["draft"]["draft"])
        with self.assertRaisesRegex(ValueError, "already has assets"):
            self.publish()
        self.assertEqual(len(self.state["writes"]), 2)


if __name__ == "__main__":
    unittest.main()
