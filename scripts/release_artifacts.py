#!/usr/bin/env python3
"""Package and verify the shared native payload used by distribution channels."""

import argparse
from contextlib import contextmanager
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import stat
import subprocess
import tarfile
import tempfile
import zipfile


HOMEBREW_PLATFORMS = ("linux-amd64", "macos-arm64")
PLATFORMS = (*HOMEBREW_PLATFORMS, "windows-amd64")
# STATUS_INVALID_IMAGE_NOT_MZ: Windows reports a DLL it cannot load only through the exit code.
WINDOWS_DAMAGED_DLL = 0xC000012F
RELEASE_TAG = re.compile(r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?\Z")


def checked_version(value):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]*", value):
        raise ValueError(f"unsafe artifact version: {value!r}")
    return value


def version():
    if os.environ.get("GITHUB_REF_TYPE") == "tag":
        value = os.environ["GITHUB_REF_NAME"]
        if not RELEASE_TAG.fullmatch(value):
            raise ValueError(f"release tag must be vMAJOR.MINOR.PATCH[-PRERELEASE]: {value}")
        tag_commit = subprocess.check_output(["git", "rev-parse", f"{value}^{{commit}}"], text=True)
        head = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True)
        if tag_commit != head:
            raise ValueError("release tag does not identify the checked-out commit")
        return value
    return checked_version(subprocess.check_output(
        ["git", "describe", "--tags", "--match", "v[0-9]*", "--always", "--dirty"], text=True).strip())


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def archive_name(value, platform):
    checked_version(value)
    if platform not in PLATFORMS:
        raise ValueError(f"unsupported platform: {platform}")
    return f"obey-voice-{value}-{platform}{archive_suffix(platform)}"


def archive_suffix(platform):
    return ".zip" if platform == "windows-amd64" else ".tar.gz"


def executable(platform):
    return "obey-voice.exe" if platform == "windows-amd64" else "obey-voice"


def libraries(platform):
    # Windows looks for DLLs in the program's own folder, not in lib/.
    return {"linux-amd64": ("lib/libsherpa-onnx-c-api.so", "lib/libonnxruntime.so"),
            "macos-arm64": ("lib/libsherpa-onnx-c-api.dylib", "lib/libonnxruntime.dylib"),
            "windows-amd64": ("sherpa-onnx-c-api.dll", "onnxruntime.dll")}[platform]


def required_files(platform):
    module = platform.split("-")[0]
    files = {executable(platform), "LICENSE", "NOTICE", *libraries(platform),
             f"licenses/sherpa-onnx-go-{module}-LICENSE",
             "licenses/onnxruntime-LICENSE", "licenses/onnxruntime-ThirdPartyNotices.txt"}
    if platform == "windows-amd64":
        files.add("licenses/mingw-w64-runtime-COPYING.txt")
    return files


def write_archive(stage, archive, root):
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as bundle:
            for path in sorted(p for p in stage.rglob("*") if p.is_file()):
                bundle.write(path, f"{root}/{path.relative_to(stage).as_posix()}")
        return
    with tarfile.open(archive, "w:gz", format=tarfile.PAX_FORMAT) as tar:
        tar.add(stage, arcname=root)


@contextmanager
def open_archive(archive):
    """Yield (name, kind, mode, open) for each entry; kind is file, dir or other."""
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as bundle:
            entries = []
            for info in bundle.infolist():
                mode = info.external_attr >> 16
                special = stat.S_IFMT(mode) not in (0, stat.S_IFREG, stat.S_IFDIR)
                kind = "other" if special else "dir" if info.is_dir() else "file"
                name = info.filename[:-1] if kind == "dir" else info.filename
                entries.append((name, kind, mode, lambda info=info: bundle.open(info)))
            yield entries
        return
    with tarfile.open(archive, "r:gz") as tar:
        yield [(member.name, "file" if member.isfile() else "dir" if member.isdir() else "other",
                member.mode, lambda member=member: tar.extractfile(member)) for member in tar.getmembers()]


def package(stage, platform, value, output):
    name = archive_name(value, platform)
    files = sorted(p for p in stage.rglob("*") if p.is_file() and p.name != "manifest.json")
    if any(p.is_symlink() for p in stage.rglob("*")):
        raise ValueError("native stage must contain regular files, not symlinks")
    relative = {p.relative_to(stage).as_posix() for p in files}
    missing = required_files(platform) - relative
    if missing:
        raise ValueError(f"missing native payload files: {sorted(missing)}")
    manifest = {"name": "obey-voice", "version": value, "platform": platform,
                "built_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "files": [{"path": p.relative_to(stage).as_posix(), "sha256": digest(p)} for p in files]}
    (stage / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", newline="\n")
    output.mkdir(parents=True, exist_ok=True)
    archive = output / name
    write_archive(stage, archive, f"obey-voice-{platform}")
    (output / (name + ".sha256")).write_text(f"{digest(archive)}  {name}\n", newline="\n")
    verify(archive, value, platform)
    # The Apple app's local vendor-engine workflow consumes the unversioned path.
    # Public releases use only the versioned archive and its checksum sidecar.
    shutil.copyfile(archive, stage.parent / f"obey-voice-{platform}{archive_suffix(platform)}")
    print(archive)


def verify(archive, value, platform):
    expected = archive_name(value, platform)
    if archive.name != expected:
        raise ValueError(f"expected archive name {expected}, got {archive.name}")
    checksum = archive.with_name(expected + ".sha256").read_text()
    if checksum != f"{digest(archive)}  {expected}\n":
        raise ValueError(f"archive checksum mismatch: {expected}")
    root = f"obey-voice-{platform}"
    with open_archive(archive) as members:
        entries = {}
        modes = {}
        seen = set()
        for name, kind, mode, open_entry in members:
            path = PurePosixPath(name)
            if (path.is_absolute() or ".." in path.parts or not path.parts
                    or name != path.as_posix() or "\\" in name
                    or path.parts[0] != root or name in seen
                    or kind == "other"):
                raise ValueError(f"unsafe archive entry: {name}")
            seen.add(name)
            if kind == "file":
                relative = path.relative_to(root).as_posix()
                entries[relative], modes[relative] = open_entry, mode
        if "manifest.json" not in entries:
            raise ValueError("missing manifest.json")
        manifest = json.load(entries["manifest.json"]())
        if (manifest.get("name"), manifest.get("version"), manifest.get("platform")) != ("obey-voice", value, platform):
            raise ValueError("manifest identity does not match the release")
        records = manifest["files"]
        declared = {record["path"] for record in records}
        if len(declared) != len(records) or declared != entries.keys() - {"manifest.json"}:
            raise ValueError("manifest file inventory does not match archive")
        if required_files(platform) - declared:
            raise ValueError("archive is missing required native payload files")
        if platform != "windows-amd64" and not modes["obey-voice"] & 0o111:
            raise ValueError("obey-voice is not executable")
        for record in records:
            with entries[record["path"]]() as stream:
                actual = hashlib.file_digest(stream, "sha256").hexdigest()
            if actual != record["sha256"]:
                raise ValueError(f"payload checksum mismatch: {record['path']}")


def extract(archive, destination):
    # verify() has already rejected unsafe names and links.
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as bundle:
            bundle.extractall(destination)
        return
    with tarfile.open(archive, "r:gz") as tar:
        tar.extractall(destination, filter="data")


def smoke_environment(scratch, platform):
    env = {key: val for key, val in os.environ.items()
           if not key.startswith(("DYLD_", "LD_", "OBEY_VOICE_", "SAMANTHA_"))}
    env.update(HOME=scratch, XDG_CONFIG_HOME=scratch, XDG_CACHE_HOME=scratch, NO_COLOR="1")
    if platform == "windows-amd64":
        # PATH is part of the DLL search, so keep the builder's compiler out of it.
        env.update(USERPROFILE=scratch, PATH=os.path.join(os.environ["SYSTEMROOT"], "System32"))
        import ctypes
        # SEM_FAILCRITICALERRORS, inherited by the program: no dialog for a damaged DLL.
        ctypes.windll.kernel32.SetErrorMode(0x0001)
    return env


def reports_broken_library(result, library, platform):
    if platform == "windows-amd64":
        return result.returncode & 0xFFFFFFFF == WINDOWS_DAMAGED_DLL
    return result.returncode != 0 and library.encode() in result.stderr


def smoke(archive, value, platform):
    verify(archive, value, platform)
    with tempfile.TemporaryDirectory(prefix="obey-voice-release-") as scratch:
        extract(archive, scratch)
        root = Path(scratch) / f"obey-voice-{platform}"
        program = str(root / executable(platform))
        env = smoke_environment(scratch, platform)
        result = subprocess.run([program, "--version"], cwd=scratch,
                                env=env, check=True, text=True, capture_output=True, timeout=30)
        if value not in result.stdout.split():
            raise ValueError(f"CLI version does not match {value}: {result.stdout!r}")
        print(result.stdout.strip())
        # Prove the executable depends on the bundled library, not the module cache.
        for name in libraries(platform):
            library = root / name
            hidden = library.with_suffix(".missing")
            library.rename(hidden)
            if platform == "windows-amd64":
                # Windows has its own onnxruntime.dll in System32, so with ours gone the
                # program would load that one. A damaged copy shows ours is tried first.
                library.write_text("not a DLL")
            try:
                broken = subprocess.run([program, "--version"], cwd=scratch,
                                         env=env, capture_output=True, timeout=30)
                if not reports_broken_library(broken, library.name, platform):
                    raise ValueError(f"expected loader failure without a usable bundled {library.name}; check dependency paths")
            finally:
                hidden.replace(library)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("version")
    for command in ("package", "verify", "smoke"):
        sub = commands.add_parser(command)
        sub.add_argument("path", type=Path)
        sub.add_argument("platform", choices=PLATFORMS)
        sub.add_argument("version")
        if command == "package":
            sub.add_argument("--output", type=Path, default=Path("dist/release"))
    args = parser.parse_args()
    if args.command == "version":
        print(version())
    elif args.command == "package":
        package(args.path, args.platform, args.version, args.output)
    else:
        globals()[args.command](args.path, args.version, args.platform)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError, tarfile.TarError, zipfile.BadZipFile, subprocess.SubprocessError) as error:
        raise SystemExit(f"release artifact: {error}") from error
