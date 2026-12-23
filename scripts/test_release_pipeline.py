"""Publication ordering, partial recovery and channel rejection regression tests."""

import base64
import hashlib
import json
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import Mock, call, patch

from release_homebrew import Homebrew, TAGS, bottle_formula, reject_downgrade, validate_bottles
from release_pipeline import check_npm_downgrade, execute, load_config, mark_latest, verify_npm_package
from release_scoop import Scoop, reject_downgrade as reject_scoop_downgrade, render as render_manifest
from release_service import GitHub, ReleaseError


REPO = "Obedience-Corp/homebrew-tap"
TAG = "v0.3.0"
SOURCE = "a" * 40
BASE = '''class ObeyVoice < Formula
  url "https://github.com/Obedience-Corp/obey-voice/releases/download/v0.3.0/obey-voice-v0.3.0-linux-amd64.tar.gz"
  license "AGPL-3.0-only"
end
'''


def fixture(directory):
    for target in TAGS:
        archive = directory / f"obey-voice-0.3.0.{target}.bottle.tar.gz"
        archive.write_bytes(f"synthetic bottle: {target}".encode())
        metadata = {"obedience-corp/tap/obey-voice": {
            "formula": {"pkg_version": "0.3.0", "tap_git_revision": SOURCE,
                        "tap_git_path": "Formula/obey-voice.rb", "tap_git_remote": f"https://github.com/{REPO}"},
            "bottle": {"root_url": f"https://github.com/{REPO}/releases/download/obey-voice-v0.3.0",
                       "rebuild": 0, "cellar": "any", "tags": {target: {
                           "filename": archive.name,
                           "local_filename": archive.name.replace("voice-0", "voice--0"),
                           "sha256": hashlib.sha256(archive.read_bytes()).hexdigest()}}}}}
        (directory / f"obey-voice--0.3.0.{target}.bottle.json").write_text(json.dumps(metadata))


class FakeGitHub:
    def __init__(self, directory):
        self.directory = directory
        self.main = BASE.replace("v0.3.0", "v0.2.0")
        self.branch = None
        self.events = []
        self.draft = True
        self.fail_mode = None
        self.block_merge = False
        self.downgrade_before_publish = False

    def file(self, repo, path, ref):
        return (BASE if ref == SOURCE else self.main if ref == "main" else self.branch), "blob"

    def ref(self, repo, ref):
        return "b" * 40

    def release(self, repo, tag):
        return {"isDraft": self.draft, "url": "https://example.invalid/release",
                "assets": [{"name": p.name} for p in self.directory.iterdir()]}

    def download_release(self, repo, tag, directory, names):
        directory.mkdir(parents=True, exist_ok=True)
        for name in names:
            shutil.copyfile(self.directory / name, directory / name)

    def update_formula(self, repo, branch, text):
        self.branch = text
        self.events.append("formula")
        return "b" * 40

    def pr(self, repo, branch, tag):
        return {"number": 1, "isDraft": True, "url": "https://example.invalid/pr"}

    def workflow(self, repo, workflow, ref, sha, inputs):
        mode = inputs["mode"]
        self.events.append(mode)
        if mode == self.fail_mode:
            raise ReleaseError("synthetic workflow failure")
        if mode == "verify" and self.downgrade_before_publish:
            self.main = BASE.replace("v0.3.0", "v0.4.0")
        if mode == "public":
            assert not self.draft
            assert "bottle do" in self.main
        return 42

    def gh(self, *args):
        if args[:2] != ("release", "edit"):
            raise AssertionError(args)
        self.events.append("publish")
        self.draft = False
        return ""

    def merge(self, repo, pr, sha):
        self.events.append("merge")
        if self.block_merge:
            raise ReleaseError("review required")
        assert not self.draft
        self.main = self.branch


class ReleasePipelineTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        fixture(self.directory)
        self.github = FakeGitHub(self.directory)
        self.reports = []
        self.adapter = Homebrew(self.github, {"repository": REPO, "workflow": "bottles.yml"},
                                TAG, BASE, lambda *args, **kwargs: self.reports.append((args, kwargs)))
        self.readback = patch("release_homebrew.public_bytes",
                              side_effect=lambda url: (self.directory / url.rsplit("/", 1)[1]).read_bytes())
        self.readback.start()
        self.addCleanup(self.readback.stop)

    def edit_metadata(self, target, mutate):
        path = self.directory / f"obey-voice--0.3.0.{target}.bottle.json"
        document = json.loads(path.read_text())
        mutate(document["obedience-corp/tap/obey-voice"])
        path.write_text(json.dumps(document))

    def test_publish_readback_precedes_merge_and_public_install(self):
        self.adapter.run()
        self.assertEqual(self.github.events, ["formula", "verify", "publish", "merge", "public"])
        self.assertEqual(self.reports[-1][0], ("homebrew", "verified"))

    def test_new_channel_release_builds_stages_verifies_and_merges(self):
        self.release_from_nothing()

    def test_build_resumes_after_its_formula_pr_was_merged_early(self):
        self.github.main = BASE

        def pr(repo, branch, tag):
            if self.github.branch == self.github.main:
                raise ReleaseError("No commits between main and the release branch")
            return {"number": 2, "isDraft": True, "url": "https://example.invalid/second-pr"}

        with patch.object(self.github, "pr", side_effect=pr) as opened:
            self.release_from_nothing()
        opened.assert_called_once()
        self.assertIn("bottle do", self.github.main)

    def release_from_nothing(self):
        with tempfile.TemporaryDirectory() as build_dir:
            build = Path(build_dir)
            fixture(build)
            source = "b" * 40
            for path in build.glob("*.json"):
                data = json.loads(path.read_text())
                data["obedience-corp/tap/obey-voice"]["formula"]["tap_git_revision"] = source
                path.write_text(json.dumps(data))
            for path in self.directory.iterdir():
                path.unlink()
            created = False
            original_release = self.github.release
            original_gh = self.github.gh

            def release(repo, tag):
                return original_release(repo, tag) if created else None

            def gh(*args):
                nonlocal created
                if args[:2] == ("release", "create"):
                    created = True
                    return ""
                if args[:2] == ("release", "upload"):
                    path = Path(args[-1])
                    shutil.copyfile(path, self.directory / path.name)
                    return ""
                if args[:2] == ("run", "download"):
                    output = Path(args[args.index("--dir") + 1])
                    for target, platform in zip(TAGS, ("macos-arm64", "linux-amd64")):
                        root = output / f"obey-voice-bottle-{platform}"
                        (root / "bottles").mkdir(parents=True)
                        public_name = f"obey-voice-0.3.0.{target}.bottle.tar.gz"
                        shutil.copyfile(build / public_name, root / "bottles" / public_name.replace("voice-0", "voice--0"))
                        metadata = f"obey-voice--0.3.0.{target}.bottle.json"
                        shutil.copyfile(build / metadata, root / "bottles" / metadata)
                        (root / "evidence.json").write_text(json.dumps({
                            "tap_commit": source, "version": "0.3.0", "public_native_download": True,
                            "poured_from_bottle": True, "revision_upgrade": True,
                            "user_data_preserved": True, "uninstalled": True}))
                    return ""
                return original_gh(*args)

            with patch.object(self.github, "release", side_effect=release), patch.object(self.github, "gh", side_effect=gh):
                self.adapter.run()
            steps = [self.github.events.index(name) for name in ("build", "verify", "publish", "merge", "public")]
            self.assertEqual(steps, sorted(steps))
            self.assertFalse(self.github.draft)
            validate_bottles(self.directory, TAG, REPO)

    def test_staged_install_failure_never_publishes_or_merges(self):
        self.github.fail_mode = "verify"
        with self.assertRaisesRegex(ReleaseError, "workflow failure"):
            self.adapter.run()
        self.assertTrue(self.github.draft)
        self.assertNotIn("merge", self.github.events)

    def test_public_readback_mismatch_never_merges(self):
        with patch("release_homebrew.public_bytes", return_value=b"wrong bytes"):
            with self.assertRaisesRegex(ReleaseError, "readback differs"):
                self.adapter.run()
        self.assertNotIn("merge", self.github.events)

    def test_retry_after_review_block_reuses_published_bytes(self):
        self.github.block_merge = True
        with self.assertRaisesRegex(ReleaseError, "review required"):
            self.adapter.run()
        self.assertFalse(self.github.draft)
        self.github.block_merge = False
        self.github.events.clear()
        self.adapter.run()
        self.assertNotIn("publish", self.github.events)
        self.assertNotIn("build", self.github.events)
        self.assertEqual(self.github.main, self.github.branch)

    def test_already_merged_draft_is_recovered_before_claiming_success(self):
        entries, _ = validate_bottles(self.directory, TAG, REPO)
        self.github.main = bottle_formula(BASE, entries, TAG, REPO)
        self.adapter.run()
        self.assertIn("publish", self.github.events)
        self.assertNotIn("merge", self.github.events)
        self.assertEqual(self.github.events[-1], "public")

    def test_newer_release_during_build_prevents_old_publication(self):
        self.github.downgrade_before_publish = True
        with self.assertRaisesRegex(ReleaseError, "downgrade"):
            self.adapter.run()
        self.assertTrue(self.github.draft)
        self.assertNotIn("merge", self.github.events)

    def test_wrong_bottle_source_formula_is_rejected(self):
        original = self.github.file
        self.github.file = lambda repo, path, ref: ((BASE + "changed install\n", "blob")
                                                   if ref == SOURCE else original(repo, path, ref))
        with self.assertRaisesRegex(ReleaseError, "verified native assets"):
            self.adapter.run()
        self.assertEqual(self.github.events, [])

    def test_corrupt_bottle_is_rejected(self):
        (self.directory / "obey-voice-0.3.0.arm64_sequoia.bottle.tar.gz").write_bytes(b"bad")
        with self.assertRaisesRegex(ReleaseError, "checksum mismatch"):
            validate_bottles(self.directory, TAG, REPO)

    def test_cross_commit_platform_pair_is_rejected(self):
        self.edit_metadata(TAGS[0], lambda data: data["formula"].update(tap_git_revision="c" * 40))
        with self.assertRaisesRegex(ReleaseError, "different tap commits"):
            validate_bottles(self.directory, TAG, REPO)

    def test_metadata_cannot_escape_download_directory(self):
        self.edit_metadata(TAGS[0], lambda data: data["bottle"]["tags"][TAGS[0]].update(filename="../outside"))
        with self.assertRaisesRegex(ReleaseError, "filename"):
            validate_bottles(self.directory, TAG, REPO)

    def test_missing_platform_is_not_accepted(self):
        (self.directory / "obey-voice--0.3.0.x86_64_linux.bottle.json").unlink()
        with self.assertRaises(FileNotFoundError):
            validate_bottles(self.directory, TAG, REPO)

    def test_published_partial_release_cannot_be_replaced(self):
        (self.directory / "obey-voice--0.3.0.x86_64_linux.bottle.json").unlink()
        self.github.draft = False
        with self.assertRaisesRegex(ReleaseError, "incomplete"):
            self.adapter.run()
        self.assertEqual(self.github.events, [])

    def test_partial_draft_upload_resumes_without_clobbering_assets(self):
        with tempfile.TemporaryDirectory() as build_dir, tempfile.TemporaryDirectory() as stage_dir:
            build = Path(build_dir)
            fixture(build)
            entries, _ = validate_bottles(build, TAG, REPO)
            existing = self.directory / "obey-voice-0.3.0.arm64_sequoia.bottle.tar.gz"
            for path in self.directory.iterdir():
                if path != existing:
                    path.unlink()
            original = existing.read_bytes()
            def upload(*args):
                self.assertEqual(args[:2], ("release", "upload"))
                self.assertNotIn("--clobber", args)
                path = Path(args[-1])
                shutil.copyfile(path, self.directory / path.name)
                return ""
            with patch.object(self.github, "gh", side_effect=upload) as gh:
                self.adapter.stage(Path(stage_dir), entries, SOURCE)
            self.assertEqual(gh.call_count, 3)
            self.assertEqual(existing.read_bytes(), original)
            validate_bottles(self.directory, TAG, REPO)

    def test_conflicting_partial_draft_is_not_overwritten(self):
        with tempfile.TemporaryDirectory() as build_dir, tempfile.TemporaryDirectory() as stage_dir:
            fixture(Path(build_dir))
            entries, _ = validate_bottles(Path(build_dir), TAG, REPO)
            existing = self.directory / "obey-voice-0.3.0.arm64_sequoia.bottle.tar.gz"
            existing.write_bytes(b"different previously staged artifact")
            with self.assertRaisesRegex(ReleaseError, "different bytes"):
                self.adapter.stage(Path(stage_dir), entries, SOURCE)
            self.assertEqual(existing.read_bytes(), b"different previously staged artifact")

    def test_semantic_downgrade_handles_two_digit_components(self):
        with self.assertRaisesRegex(ReleaseError, "downgrade"):
            reject_downgrade(BASE.replace("v0.3.0", "v0.10.0"), "v0.9.0")

    def test_disabled_npm_never_claims_publication(self):
        config = {"repository": "Obedience-Corp/obey-voice",
                  "channels": {"npm": {"enabled": False, "reason": "not packaged"}}}
        reports = []
        with patch("release_pipeline.preflight", return_value={"source_sha": SOURCE, "resume": True}), \
                patch("release_pipeline.native_release"), patch("release_pipeline.mark_latest"):
            execute(self.github, config, TAG, lambda *args, **kwargs: reports.append((args, kwargs)))
        self.assertEqual(reports, [(("npm", "not-configured"), {"reason": "not packaged"})])
        self.assertEqual(self.github.events, [])

    def latest(self, tag, answers):
        """Run mark_latest against a GitHub that names these releases as latest, in order."""
        github, reports = Mock(), []
        github.api.side_effect = [name and {"tag_name": name} for name in answers]
        mark_latest(github, "Obedience-Corp/obey-voice", tag, lambda name, status, **_: reports.append((name, status)))
        return github.gh.call_args_list, reports

    def test_finished_release_becomes_latest(self):
        edit = [call("release", "edit", "v0.10.0", "-R", "Obedience-Corp/obey-voice", "--latest")]
        for before in ("v0.9.0", None):
            self.assertEqual(self.latest("v0.10.0", [before, "v0.10.0"]), (edit, [("github_latest", "verified")]))
        self.assertEqual(self.latest("v0.10.0", ["v0.10.0"]), ([], [("github_latest", "verified")]))

    def test_older_release_does_not_take_latest_from_a_newer_one(self):
        self.assertEqual(self.latest("v0.9.0", ["v0.10.0"]), ([], [("github_latest", "unchanged")]))

    def test_latest_that_did_not_move_is_an_error(self):
        with self.assertRaisesRegex(ReleaseError, "latest release"):
            self.latest("v0.10.0", ["v0.9.0", "v0.9.0"])

    def test_latest_moves_only_after_every_channel_succeeds(self):
        config = {"repository": "Obedience-Corp/obey-voice",
                  "channels": {"homebrew_cask": {"enabled": True, "repository": REPO}}}
        for failure in (None, ReleaseError("install failed")):
            with patch("release_pipeline.preflight", return_value={"source_sha": SOURCE, "resume": True}), \
                    patch("release_pipeline.native_release"), patch("release_pipeline.Desktop") as desktop, \
                    patch("release_pipeline.mark_latest") as latest:
                desktop.return_value.run.side_effect = failure
                if failure:
                    with self.assertRaises(ReleaseError):
                        execute(self.github, config, TAG, lambda *args, **kwargs: None)
                    latest.assert_not_called()
                else:
                    execute(self.github, config, TAG, lambda *args, **kwargs: None)
                    latest.assert_called_once()

    def test_enabling_unknown_adapter_or_empty_npm_fails_closed(self):
        path = self.directory / "config.json"
        for channels in ({"future": {"enabled": True, "workflow": "release.yml"}},
                         {"npm": {"enabled": True, "workflow": "release.yml", "packages": []}}):
            path.write_text(json.dumps({"repository": "Obedience-Corp/obey-voice", "channels": channels}))
            with self.assertRaises(ReleaseError):
                load_config(path)

    def test_npm_verifies_source_and_public_tarball_integrity(self):
        content = b"synthetic npm tarball"
        metadata = {"name": "@obey/voice", "version": "0.3.0", "gitHead": SOURCE,
                    "dist": {"tarball": "https://registry.npmjs.org/voice.tgz",
                             "integrity": "sha512-" + base64.b64encode(hashlib.sha512(content).digest()).decode()}}
        with patch("release_pipeline.public_bytes", side_effect=[json.dumps(metadata).encode(), content]):
            verify_npm_package("@obey/voice", TAG, SOURCE)
        with patch("release_pipeline.public_bytes", side_effect=[json.dumps(metadata).encode(), b"corrupt"]):
            with self.assertRaisesRegex(ReleaseError, "integrity mismatch"):
                verify_npm_package("@obey/voice", TAG, SOURCE)
        metadata["gitHead"] = "d" * 40
        with patch("release_pipeline.public_bytes", return_value=json.dumps(metadata).encode()):
            with self.assertRaisesRegex(ReleaseError, "source does not match"):
                verify_npm_package("@obey/voice", TAG, SOURCE)

    def test_npm_latest_downgrade_is_rejected_before_dispatch(self):
        with patch("release_pipeline.public_bytes", return_value=b'{"version":"0.10.0"}'):
            with self.assertRaisesRegex(ReleaseError, "downgrade"):
                check_npm_downgrade(["@obey/voice"], "v0.9.0")


class ScoopTests(unittest.TestCase):
    TAG = "v0.8.1"

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        native = Path(temporary.name)
        archive = native / "obey-voice-v0.8.1-windows-amd64.zip"
        archive.write_bytes(b"synthetic zip")
        self.wanted = render_manifest(self.TAG, hashlib.sha256(b"synthetic zip").hexdigest())
        self.files = {"main": None, "release/obey-voice-v0.8.1": None}
        self.events, self.reports, self.merges, self.failing = [], [], True, None
        github = Mock()
        github.file.side_effect = lambda repo, path, ref: (self.files[ref], "blob" if self.files[ref] else None)
        github.ref.return_value = SOURCE
        github.api.side_effect = self.put
        github.gh.return_value = json.dumps([{"number": 1, "isDraft": False, "url": "https://example.invalid/pr"}])
        github.workflow.side_effect = self.workflow
        github.merge.side_effect = self.merge
        self.scoop = Scoop(github, {"repository": "Obedience-Corp/scoop-bucket", "workflow": "obey-voice.yml"},
                           self.TAG, native, lambda *args, **kwargs: self.reports.append(args))
        public = patch("release_scoop.public_bytes", side_effect=lambda url: self.files["main"].encode())
        public.start()
        self.addCleanup(public.stop)

    def put(self, path, body, method=None):
        self.files[body["branch"]] = base64.b64decode(body["content"]).decode()
        return {"commit": {"sha": SOURCE}}

    def workflow(self, repo, workflow, ref, sha, inputs):
        self.events.append(inputs["mode"])
        if inputs["mode"] == self.failing:
            raise ReleaseError("synthetic workflow failure")
        return 42

    def merge(self, repo, pr, sha):
        self.events.append("merge")
        if self.merges:
            self.files["main"] = self.files["release/obey-voice-v0.8.1"]

    def test_first_version_is_checked_before_it_is_merged(self):
        self.scoop.run()
        self.assertEqual(self.events, ["verify", "merge", "public"])
        self.assertEqual(self.files["main"], self.wanted)
        self.assertEqual(self.reports[-1], ("scoop", "verified"))

    def test_failed_install_check_publishes_nothing(self):
        self.failing = "verify"
        with self.assertRaisesRegex(ReleaseError, "synthetic"):
            self.scoop.run()
        self.assertEqual((self.events, self.files["main"]), (["verify"], None))

    def test_resume_after_merge_checks_the_public_install_only(self):
        self.files["main"] = self.wanted
        self.scoop.run()
        self.assertEqual(self.events, ["public"])

    def test_unmerged_manifest_is_not_reported_as_published(self):
        self.merges = False
        with self.assertRaisesRegex(ReleaseError, "awaits review"):
            self.scoop.run()
        self.assertNotIn(("scoop", "verified"), self.reports)

    def test_newer_or_unreadable_manifest_is_never_replaced(self):
        reject_scoop_downgrade(None, self.TAG)
        reject_scoop_downgrade('{"version": "0.8.0"}', self.TAG)
        for text in ('{"version": "0.10.0"}', '{"version": "nightly"}', "{}", "not json"):
            with self.assertRaises(ReleaseError):
                reject_scoop_downgrade(text, self.TAG)

    def test_manifest_installs_the_versioned_archive(self):
        archive = json.loads(self.wanted)["architecture"]["64bit"]
        self.assertTrue(archive["url"].endswith("/v0.8.1/obey-voice-v0.8.1-windows-amd64.zip"))
        self.assertEqual(archive["extract_dir"], "obey-voice-windows-amd64")


class WorkflowSelectionTests(unittest.TestCase):
    def test_formula_update_uses_contents_put_with_existing_blob_guard(self):
        github = GitHub()
        with patch.object(github, "file", return_value=("old formula", "old-blob")), \
                patch("release_service.command", return_value=json.dumps({"commit": {"sha": SOURCE}})) as call:
            self.assertEqual(github.update_formula(REPO, "release", "new formula"), SOURCE)
            args = call.call_args.args
            self.assertIn("--method", args)
            self.assertEqual(args[args.index("--method") + 1], "PUT")
            request = json.loads(call.call_args.kwargs["data"])
            self.assertEqual(request["sha"], "old-blob")
            self.assertEqual(request["branch"], "release")

    def test_verify_does_not_reuse_successful_build_run(self):
        github = GitHub(timeout=10, poll=0)
        runs = [[{"databaseId": 1, "headSha": SOURCE, "event": "workflow_dispatch",
                  "displayTitle": "Obey Voice build @ release"}],
                [{"databaseId": 2, "headSha": SOURCE, "event": "workflow_dispatch",
                  "displayTitle": "Obey Voice verify @ release"}]]
        def gh(*args):
            if args[:2] == ("run", "list"):
                return json.dumps(runs.pop(0))
            self.assertEqual(args[:2], ("workflow", "run"))
            return ""
        with patch.object(github, "gh", side_effect=gh), patch.object(github, "api", return_value={
                "head_sha": SOURCE, "status": "completed", "conclusion": "success", "run_attempt": 1}):
            self.assertEqual(github.workflow(REPO, "bottles.yml", "release", SOURCE, {"mode": "verify"}), 2)

    def test_failure_rerun_waits_for_new_attempt(self):
        github = GitHub(timeout=10, poll=0)
        old = {"head_sha": SOURCE, "status": "completed", "conclusion": "failure", "run_attempt": 1}
        new = {**old, "conclusion": "success", "run_attempt": 2}
        with patch.object(github, "gh", side_effect=[json.dumps([{
                "databaseId": 1, "headSha": SOURCE, "event": "workflow_dispatch", "displayTitle": "release"}]), ""]), \
                patch.object(github, "api", side_effect=[old, old, new]):
            self.assertEqual(github.workflow(REPO, "release.yml", "v0.3.0", SOURCE), 1)
