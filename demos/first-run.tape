# A new install with Ollama stopped: the app says what is missing and stays
# open. Ollama starts, Try again lists its models, and the chosen one answers.
# Disposable HOME under /tmp and a stand-in Ollama with invented models.

Output "demos/first-run.gif"

Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 15
Set Width 1120
Set Height 560
Set Padding 16
Set Margin 0
Set BorderRadius 0
Set Framerate 24
Set TypingSpeed 45ms
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#8be9fd","brightWhite":"#ffffff"}

Hide
Type "unset NO_COLOR; unset CLICOLOR; export CLICOLOR_FORCE=1 FORCE_COLOR=1" Enter
Type "export TERM=xterm-256color COLORFGBG=15\;0 OBEY_VOICE_COLOR_PROFILE=truecolor" Enter
Type "export PATH=$PWD/bin:$PATH FIXTURE=$PWD/demos/fixtures/first-run.py" Enter
Type "rm -rf /tmp/obey-voice-first-run-demo && mkdir -p /tmp/obey-voice-first-run-demo" Enter
Type "export HOME=/tmp/obey-voice-first-run-demo OLLAMA_HOST=http://127.0.0.1:18434" Enter
Type "export OBEY_VOICE_FREE_MEM_BYTES=16000000000" Enter
Type "cd /tmp/obey-voice-first-run-demo" Enter
Type "(sleep 16; exec python3 $FIXTURE 18434) & sleep 0.2; clear" Enter
Sleep 600ms
Show

Type "obey-voice -t -n" Sleep 300ms Enter
Sleep 2500ms
Enter
Sleep 1200ms
Enter
Sleep 5s
# Ollama is started here, outside the app.
Sleep 7s
Enter
Sleep 4s
Enter
Sleep 4s
Type "Hello!" Sleep 400ms Enter
Sleep 4s

Hide
Ctrl+C
Ctrl+C
Sleep 1s
Type "kill %1" Enter
