# Keep jobs in the project folder: the switch in Settings, then one persona's
# own choice. No model, audio, or credentials.
# Run: just demo-jobs-folder
Output demos/jobs-folder.gif

Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 14
Set Width 1500
Set Height 980
Set Padding 16
Set Margin 0
Set BorderRadius 0
Set Framerate 24
Set TypingSpeed 35ms
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#a4f0ff","brightWhite":"#ffffff"}

Hide
Type "bash demos/fixtures/jobs-folder.sh" Enter
Sleep 4s
Down@150ms 8
Sleep 500ms
Show
Sleep 800ms
Enter
Sleep 1500ms
# Settings, Workers.
Type "2"
Sleep 1500ms
Down@200ms 6
Sleep 3s
Type " "
Sleep 3s
Escape
Sleep 1s
# Personas, edit, up from the top to the last rows.
Up@150ms 7
Sleep 500ms
Enter
Sleep 1s
Down
Sleep 400ms
Type "e"
Sleep 1500ms
Up@300ms 2
Sleep 3s
Right
Sleep 1500ms
Right
Sleep 2500ms
Ctrl+J
Sleep 2s
Escape
Sleep 500ms
Escape
Sleep 500ms
Type "q"
Sleep 2500ms
