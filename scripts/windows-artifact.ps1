# Builds, packages and checks the Windows x64 release zip in dist\release.
# Needs Go, a 64-bit MinGW GCC and Python 3.12+ on PATH.
$ErrorActionPreference = "Stop"
$platform = "windows-amd64"

function Assert-Native([string]$What) {
    if ($LASTEXITCODE -ne 0) { throw "$What failed" }
}

Push-Location (Join-Path $PSScriptRoot "..")
try {
    $version = python scripts/release_artifacts.py version
    Assert-Native "reading the version"
    $stage = "dist\obey-voice-$platform"
    if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
    & scripts\build-windows.ps1 -Output $stage -Version $version
    # Only the C++ API needs this one, and Obey Voice uses the C API.
    Remove-Item (Join-Path $stage "sherpa-onnx-cxx-api.dll")

    # The DLL carries its version as plain text; the notices must match it.
    $onnxruntime = "1.28.2"
    $dll = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes((Resolve-Path "$stage\onnxruntime.dll")))
    if (-not $dll.Contains("`0$onnxruntime`0")) {
        throw "bundled ONNX Runtime version no longer matches license version $onnxruntime"
    }

    $licenses = New-Item -ItemType Directory -Force "$stage\licenses"
    $module = go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-windows
    Assert-Native "finding sherpa-onnx-go-windows"
    Copy-Item LICENSE, NOTICE $stage
    Copy-Item "$module\LICENSE" "$licenses\sherpa-onnx-go-windows-LICENSE"
    Copy-Item "packaging\licenses\onnxruntime-$onnxruntime\LICENSE" "$licenses\onnxruntime-LICENSE"
    Copy-Item "packaging\licenses\onnxruntime-$onnxruntime\ThirdPartyNotices.txt" "$licenses\onnxruntime-ThirdPartyNotices.txt"
    Copy-Item "packaging\licenses\mingw-w64\COPYING.MinGW-w64-runtime.txt" "$licenses\mingw-w64-runtime-COPYING.txt"
    Get-ChildItem $stage -Recurse -File | ForEach-Object { $_.IsReadOnly = $false }
    $hashes = @{
        "onnxruntime-LICENSE" = "2f07c72751aed99790b8a4869cf2311df85a860b22ded05fa22803587a48922c"
        "onnxruntime-ThirdPartyNotices.txt" = "0e07b95f3a8d6230037707c5c4a2b554d12c4cb67369669ac255635528ffcee2"
    }
    foreach ($name in $hashes.Keys) {
        if ((Get-FileHash "$licenses\$name" -Algorithm SHA256).Hash -ne $hashes[$name]) {
            throw "$name does not match its pinned hash"
        }
    }

    python scripts/release_artifacts.py package $stage $platform $version
    Assert-Native "packaging"
    python scripts/release_artifacts.py smoke "dist\release\obey-voice-$version-$platform.zip" $platform $version
    Assert-Native "checking the zip"
} finally {
    Pop-Location
}
