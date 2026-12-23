"""Publish the native Windows archive through the owning Scoop bucket."""

import base64
import json

from release_artifacts import archive_name, digest
from release_homebrew import stable_version
from release_service import ReleaseError, public_bytes


MANIFEST = "obey-voice.json"
PLATFORM = "windows-amd64"


def render(tag, checksum):
    stable_version(tag)
    return json.dumps({
        "version": tag[1:],
        "description": "Local-first voice and text agent for the terminal",
        "homepage": "https://github.com/Obedience-Corp/obey-voice",
        "license": "AGPL-3.0-only",
        "notes": [
            "Run obey-voice to start. Replies come from a model in Ollama unless you choose another provider.",
            "Settings, personas and sessions are in %USERPROFILE%\\.obey and stay there when you uninstall.",
        ],
        "architecture": {"64bit": {
            "url": f"https://github.com/Obedience-Corp/obey-voice/releases/download/{tag}/{archive_name(tag, PLATFORM)}",
            "hash": checksum,
            "extract_dir": f"obey-voice-{PLATFORM}",
        }},
        "bin": "obey-voice.exe",
    }, indent=4) + "\n"


def reject_downgrade(text, tag):
    if text is None:
        return
    try:
        current = stable_version("v" + json.loads(text)["version"])
    except (ValueError, KeyError, TypeError, ReleaseError) as error:
        raise ReleaseError("cannot establish the existing Scoop version; refusing to replace it") from error
    if current > stable_version(tag):
        raise ReleaseError(f"Scoop already has a newer version; refusing downgrade to {tag}")


class Scoop:
    def __init__(self, github, config, tag, native, report):
        self.github, self.config, self.tag, self.report = github, config, tag, report
        self.bucket = config["repository"]
        self.branch = f"release/obey-voice-{tag}"
        # `native` holds the archives already compared with their public downloads.
        self.manifest = render(tag, digest(native / archive_name(tag, PLATFORM)))

    def current(self):
        text, _ = self.github.file(self.bucket, MANIFEST, "main")
        reject_downgrade(text, self.tag)
        return text

    def update_manifest(self):
        if self.github.ref(self.bucket, f"heads/{self.branch}") is None:
            self.github.api(f"repos/{self.bucket}/git/refs", {
                "ref": f"refs/heads/{self.branch}", "sha": self.github.ref(self.bucket, "heads/main")})
        old, blob = self.github.file(self.bucket, MANIFEST, self.branch)
        if old == self.manifest:
            return self.github.ref(self.bucket, f"heads/{self.branch}")
        body = {"branch": self.branch, "message": f"Update Obey Voice to {self.tag}",
                "content": base64.b64encode(self.manifest.encode()).decode()}
        if blob:
            body["sha"] = blob
        return self.github.api(f"repos/{self.bucket}/contents/{MANIFEST}", body, method="PUT")["commit"]["sha"]

    def pull_request(self):
        prs = json.loads(self.github.gh("pr", "list", "-R", self.bucket, "--head", self.branch,
                                       "--state", "open", "--json", "number,isDraft,url"))
        if prs:
            return prs[0]
        self.github.gh("pr", "create", "-R", self.bucket, "--head", self.branch, "--base", "main",
                       "--title", f"Release Obey Voice {self.tag}", "--body",
                       "Install the verified Windows archive. The release command checks installing, updating, "
                       "running and uninstalling through Scoop on Windows before it merges this.")
        return self.pull_request()

    def run(self):
        if self.current() != self.manifest:
            sha = self.update_manifest()
            pr = self.pull_request()
            self.report("scoop", "verifying", pr=pr["url"])
            self.github.workflow(self.bucket, self.config["workflow"], self.branch, sha, {"mode": "verify"})
            self.current()  # Another release may have advanced while the check ran.
            self.github.merge(self.bucket, pr, sha)
            if self.current() != self.manifest:
                raise ReleaseError("the Scoop manifest awaits review/merge; rerun release create afterward")
        main = self.github.ref(self.bucket, "heads/main")
        run = self.github.workflow(self.bucket, self.config["workflow"], "main", main, {"mode": "public"})
        url = f"https://raw.githubusercontent.com/{self.bucket}/{main}/{MANIFEST}"
        if public_bytes(url) != self.manifest.encode():
            raise ReleaseError("the public Scoop manifest differs from the verified one")
        self.report("scoop", "verified", version=self.tag,
                    run=f"https://github.com/{self.bucket}/actions/runs/{run}")
