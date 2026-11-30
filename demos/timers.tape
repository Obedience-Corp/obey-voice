# Real TUI with seeded timers and a stopwatch stacked one to a row: draining
# bars, amber and red urgency, a timer firing on camera, the stopwatch
# counting up, /timers, /timers cancel and /stopwatch stop.
# Run: just build && vhs demos/timers.tape
# No personal config, audio or live inference.
Output demos/timers.gif
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1300
Set Height 680
Set Padding 18
Set Margin 0
Set BorderRadius 0
Set Framerate 15
Set TypingSpeed 40ms
Set Theme {"name":"termcast","background":"#0d0d11","foreground":"#f8f8f2","cursor":"#8BE9FD","selection":"#2a2a33","black":"#16161a","red":"#ff5f57","green":"#50fa7b","yellow":"#febc2e","blue":"#57a6ff","magenta":"#bd93f9","cyan":"#8be9fd","white":"#f8f8f2","brightBlack":"#6b7280","brightRed":"#ff6e67","brightGreen":"#69ff94","brightYellow":"#ffd23f","brightBlue":"#7ab8ff","brightMagenta":"#d0a9ff","brightCyan":"#a4f0ff","brightWhite":"#ffffff"}
Hide
Type "python3 demos/fixtures/timers.py"
Enter
Sleep 4s
Enter
Sleep 1s
Enter
Sleep 2s
Show
Sleep 3s
Screenshot demos/frames/timers-strip.png
Sleep 9s
Screenshot demos/frames/timers-final.png
Sleep 5500ms
Screenshot demos/frames/timers-done.png
Sleep 2s
Type "/timers"
Enter
Sleep 2s
Type "/timers cancel pasta"
Enter
Sleep 3s
Screenshot demos/frames/timers-cancelled.png
Sleep 1s
Type "/stopwatch stop run"
Enter
Sleep 3s
Screenshot demos/frames/timers-stopwatch.png
Sleep 1s
Hide
Ctrl+C
Sleep 500ms
Ctrl+C
Sleep 1s
