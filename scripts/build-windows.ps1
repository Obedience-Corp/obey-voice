# Builds obey-voice.exe with the speech DLLs it loads from its own folder.
# Needs Go and a 64-bit MinGW GCC on PATH.
param([string]$Output = "bin\windows")

$ErrorActionPreference = "Stop"
Push-Location (Join-Path $PSScriptRoot "..")
try {
    $env:CGO_ENABLED = "1"
    New-Item -ItemType Directory -Force $Output | Out-Null
    go build -o (Join-Path $Output "obey-voice.exe") ./cmd/obey-voice
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    $module = go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-windows
    if ($LASTEXITCODE -ne 0 -or -not $module) { throw "sherpa-onnx-go-windows is not in the module cache" }
    Copy-Item -Force (Join-Path $module "lib\x86_64-pc-windows-gnu\*.dll") $Output
    & (Join-Path $Output "obey-voice.exe") --version
    if ($LASTEXITCODE -ne 0) { throw "the built program does not start" }
} finally {
    Pop-Location
}
