# A reply that comes before the voice has loaded, then a second conversation.
# Run: just demo-voice-stays-loaded. No personal config, audio device, or live inference.
Output demos/voice-stays-loaded.gif
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1200
Set Height 700
Set Padding 18
Set Margin 0
Set BorderRadius 0
Set Framerate 15
Set TypingSpeed 30ms
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#a4f0ff","brightWhite":"#ffffff"}
Hide
Type "DEMO_LOAD_SECONDS=11 python3 demos/fixtures/voice-stays-loaded.py"
Enter
Wait+Screen@45s /loading the voice/
Show
Sleep 1500ms
Type "How was the weather?"
Enter
Wait+Screen@30s /playback done/
Sleep 2s
Hide
Ctrl+C
Sleep 600ms
Ctrl+C
Sleep 500ms
Wait+Screen@30s /Type a message/
Sleep 1500ms
Show
Sleep 1s
Type "And today?"
Enter
Wait+Screen@30s /playback done/
Sleep 2s
Hide
Ctrl+C
Sleep 500ms
Ctrl+C
Sleep 2s
