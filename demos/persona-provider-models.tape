# Persona form: pi and Obey models while ollama is the app brain. Invented catalogs.
# Run: just demo-persona-provider-models
Output demos/persona-provider-models.gif

Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1320
Set Height 740
Set Padding 16
Set Margin 0
Set BorderRadius 0
Set Framerate 24
Set TypingSpeed 35ms
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#a4f0ff","brightWhite":"#ffffff"}

Hide
Type "bash demos/fixtures/persona-provider-models.sh" Enter
Sleep 3s
Down
Sleep 500ms
Enter
Sleep 1s
Up 10
Sleep 300ms
# Scout: the sixth persona in the sorted list.
Down 5
Sleep 500ms
Show
Sleep 1500ms
# Open the form on Model & voice.
Type "m"
Sleep 1500ms
# Brain: ← wraps from (default) to pi, which is not the app's brain.
Left
Sleep 1200ms
Down
Sleep 800ms
Right@900ms 4
Sleep 1200ms
# Brain: on to obey. Its catalog spans every daemon provider and loads now.
Up
Sleep 600ms
Left@600ms 2
Sleep 400ms
Down
Sleep 600ms
Sleep 2500ms
Right@900ms 5
Sleep 1500ms
# Save: the list shows the daemon provider and model.
Ctrl+J
Sleep 2500ms
Sleep 700ms
Escape
Sleep 500ms
Type "q"
Sleep 500ms
