#!/usr/bin/env bash
# Run one part of the race-instrumented Go suite, so CI can spread it over jobs.
#   ci-test-shard.sh tui-1 | tui-2 | brain | audio | rest
# "rest" is every package the other parts do not name, so a new one is always run.
set -euo pipefail

module=github.com/Obedience-Corp/obey-voice
tui=$module/internal/tui
brain=$module/pkg/voiceagent/brain
audio=$module/pkg/voiceagent/audio # and the packages under it
run=(go test -race -timeout 20m)
# The slowest package of "rest" takes three minutes. A test there that hangs is
# stopped, and named, well before the others' limit.
rest=(go test -race -timeout 8m)

# half PACKAGE REMAINDER: every second test by name, starting from the first or second.
half() {
    local names
    names="$(go test -race -list . "$1" | grep -E '^(Test|Example|Fuzz)' | awk -v r="$2" 'NR % 2 == r')"
    [ -n "$names" ] || { echo "no tests found in $1" >&2; exit 1; }
    echo "$(wc -l <<<"$names") tests in this half of $1"
    "${run[@]}" -run "^($(paste -sd'|' - <<<"$names"))\$" "$1"
}

case "${1:-}" in
    tui-1) half "$tui" 1 ;;
    tui-2) half "$tui" 0 ;;
    brain) "${run[@]}" "$brain" ;;
    audio) "${run[@]}" "$audio/..." ;;
    rest)
        packages="$(go list ./...)"
        for named in "$tui" "$brain" "$audio"; do
            grep -qxF "$named" <<<"$packages" || { echo "$named is gone; update $0" >&2; exit 1; }
        done
        # shellcheck disable=SC2046 # one argument per package
        "${rest[@]}" $(grep -vE "^($tui|$brain|$audio(/.*)?)\$" <<<"$packages")
        ;;
    *) echo "usage: $0 tui-1|tui-2|brain|audio|rest" >&2; exit 2 ;;
esac
