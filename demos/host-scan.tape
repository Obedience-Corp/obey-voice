# Use on another device: a QR code beside the address and code, scanned by a
# phone that is then allowed.
# The real screen, with an invented computer and phone. The recording terminal has
# no Kitty graphics, so this is the version in block characters.
# Run from repo root: just demo-host-scan
Output demos/host-scan.gif
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1000
Set Height 960
Set Padding 14
Set Framerate 15
Set Theme "Dracula"
Hide
Type "env OBEY_VOICE_HOST_SCAN_DEMO=1 OBEY_VOICE_TUI_IMAGES=blocks OBEY_VOICE_COLOR_PROFILE=truecolor ./bin/host-scan.test -test.run '^TestHostScanDemo$'" Enter
Sleep 1500ms
Show
Sleep 2500ms
Down
Sleep 500ms
Down
Sleep 1500ms
Enter
Sleep 9500ms
Down
Sleep 1500ms
Enter
Sleep 4s
Hide
Ctrl+C
Sleep 500ms
