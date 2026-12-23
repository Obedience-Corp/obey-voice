package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
)

// The path goes in through standard input, so no quoting can break the script.
const (
	clipboardPowerShell = "$path = [Console]::In.ReadToEnd().Trim(); " +
		"$path = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($path)); " +
		"Add-Type -AssemblyName System.Windows.Forms, System.Drawing; "
	clipboardReadPowerShell = clipboardPowerShell +
		"$image = [Windows.Forms.Clipboard]::GetImage(); if ($null -eq $image) { exit 3 }; " +
		"$image.Save($path, [Drawing.Imaging.ImageFormat]::Png)"
	clipboardWritePowerShell = clipboardPowerShell +
		"$image = [Drawing.Image]::FromFile($path); [Windows.Forms.Clipboard]::SetImage($image); $image.Dispose()"
)

func runClipboardPowerShell(ctx context.Context, script, path string) error {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command",
		"$ErrorActionPreference = 'Stop'; "+script)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString([]byte(path)))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
