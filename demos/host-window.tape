# Three invented computers in one terminal: "desk" runs `obey-voice host`, and
# "laptop" and "tablet" each `obey-voice connect` to it. Pairing, allowing the
# devices, two conversations side by side, the laptop's network cut and back.
# Run: just demo-host-window (needs tmux)
# The host, windows, pairing and links are real; the model is scripted. The
# fixture types, because the codes are different every time.
Output demos/host-window.gif
Output bin/host-window.mp4
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1600
Set Height 1040
Set Padding 14
Set Margin 0
Set BorderRadius 0
Set Framerate 15
Set PlaybackSpeed 0.6
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#a4f0ff","brightWhite":"#ffffff"}
Hide
Type "clear; python3 demos/fixtures/host-window.py"
Enter
Sleep 1500ms
Show
Wait+Screen@400s /Saved on desk/
Sleep 4s
Hide
Wait+Screen@60s /The computers are off/
