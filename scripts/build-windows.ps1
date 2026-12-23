# Builds obey-voice.exe with the speech DLLs it loads from its own folder.
# Needs Go and a 64-bit MinGW GCC on PATH.
# -Version stamps a release build.
param([string]$Output = "bin\windows", [string]$Version = "")

$ErrorActionPreference = "Stop"
Push-Location (Join-Path $PSScriptRoot "..")
try {
    $env:CGO_ENABLED = "1"
    New-Item -ItemType Directory -Force $Output | Out-Null
    $flags = @()
    if ($Version) {
        $flags = "-buildvcs=false", "-trimpath", "-ldflags",
            "-X github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd.releaseVersion=$Version"
    }
    go build @flags -o (Join-Path $Output "obey-voice.exe") ./cmd/obey-voice
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    $module = go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-windows
    if ($LASTEXITCODE -ne 0 -or -not $module) { throw "sherpa-onnx-go-windows is not in the module cache" }
    Copy-Item -Force (Join-Path $module "lib\x86_64-pc-windows-gnu\*.dll") $Output
    # The module cache is read-only, and Copy-Item keeps that.
    Get-ChildItem $Output -Filter *.dll | ForEach-Object { $_.IsReadOnly = $false }
    & (Join-Path $Output "obey-voice.exe") --version
    if ($LASTEXITCODE -ne 0) { throw "the built program does not start" }
} finally {
    Pop-Location
}
