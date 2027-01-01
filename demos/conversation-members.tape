# A persona who shares a name with somebody you talk about, and taking it out.
# Run: just demo-conversation-members. No personal config, audio device, or live inference.
Output demos/conversation-members.gif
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
Type "python3 demos/fixtures/conversation-members.py"
Enter
Wait+Screen@30s /enter select/
Sleep 500ms
Enter
Sleep 1s
Enter
Wait+Screen@30s /Type a message/
Sleep 1s
Show
Type "My son Milo turns six on Friday. Any ideas?"
Enter
Wait+Screen@30s /Wait, what party/
Sleep 3s
Type "/members"
Enter
Wait+Screen@10s /in this conversation/
Sleep 1500ms
Down@250ms 3
Sleep 700ms
Enter
Wait+Screen@10s /✓ Obey/
Sleep 1500ms
Up
Sleep 700ms
Space
Sleep 2500ms
Escape
Sleep 800ms
Type "Which cake, then?"
Enter
Wait+Screen@30s /never guess/
Sleep 3s
Type "@milo hello"
Enter
Sleep 4s
Hide
Ctrl+C
Sleep 600ms
Ctrl+C
Sleep 2s
