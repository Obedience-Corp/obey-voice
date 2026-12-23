#!/usr/bin/env bash
# Print true when the change from BASE to HEAD can behave differently on macOS.
set -euo pipefail

base="${1:?usage: ci-needs-macos.sh BASE}"
files="$(git diff --name-only --no-renames "$base" HEAD)"
if grep -qE '^(apps/desktop|internal/desktop|scripts|packaging|\.justfiles|pkg/voiceagent/decider)/|^(justfile|go\.mod|go\.sum)$|^\.github/workflows/ci\.yml$|darwin' <<<"$files"; then
    echo true
    exit
fi
# Native code, and code that picks a branch by operating system. Both sides, so a removal counts.
while IFS= read -r file; do
    for side in "$base" HEAD; do
        if git cat-file -e "$side:$file" 2>/dev/null &&
            git show "$side:$file" | grep -E 'darwin|^import "C"|^//go:build .*(unix|cgo)' >/dev/null; then
            echo true
            exit
        fi
    done
done < <(grep -E '\.go$' <<<"$files" || true)
echo false
