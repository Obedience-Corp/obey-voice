# Where model files are downloaded from

Obey Voice downloads its models at install time and checks each download
against a SHA-256 pinned in `pkg/voiceagent/config`. A pin only helps while the
URL keeps serving the same bytes. Several upstream projects replace a release
file under the same name: the Kokoro archive changed three times in 2026, and
each time fresh installs failed with "checksum mismatch" until the pin was
updated. The Parakeet archives were replaced on 2026-11-07 and 2026-12-25.

## The rule

A model that Obey Voice needs in order to work is downloaded from a release of
this repository, tagged `models-N`. Files in those releases are never replaced
or deleted. A changed model gets a new file name or a new `models-N` release,
and a new pin.

The upstream URL stays in the manifest as a fallback (`AssetArchive.FallbackURLs`).
It is tried when ours cannot be reached and is held to the same checksum.

## Hosted so far

| Asset | Release | Upstream |
|---|---|---|
| Kokoro multi-lang v1.0 (`kokoro-multi-lang-v1_0.tar.bz2`) | `models-1` | sherpa-onnx `tts-models` |

Everything else is still downloaded from upstream only and can break the same
way: voice detection, the speech recognisers, the keyword model and the speaker
models (sherpa-onnx release files), the Kokoro v1 English import, and the
whisper.cpp models (Hugging Face `main`).

## Moving an asset here

1. Download the upstream file and check it against the pin. For an archive
   whose contents matter to tests, compare the extracted files with what the
   repository records (for Kokoro: `scripts/generate_public_audio_fixtures.py
   --verify-only`).
2. Check the licence allows redistribution, and that the licence text travels
   with the file.
3. Upload it unmodified, under its original name:
   `gh release upload models-N <file>`, or `gh release create models-N
   --latest=false ...` for a new release. Add a row to the release notes with
   its SHA-256, source and licence. Then confirm that the latest release is
   still the newest `v*` one: `gh api repos/Obedience-Corp/obey-voice/releases/latest`.
   GitHub marked `models-1` as latest despite `--latest=false`, and it had to
   be put back with `gh release edit v<current> --latest`.
4. In the manifest, make the new URL the asset's `URL` and move the upstream
   URL to `FallbackURLs`. Keep the pin. An install made from the upstream URL
   is still recognised, so nobody downloads the file again.
5. Download the new URL once and compare its SHA-256 with the pin.

`models-*` tags do not match the `v*` pattern that starts a release build.
