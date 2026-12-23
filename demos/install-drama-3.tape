# Settings → Voice: choose drama-3, then install it. A real install in a
# throwaway HOME: the engine comes from its release, and the model file starts
# 300 MB short, so it shows a download continuing where it stopped.
# Run from repo root: DEMO_DIR=/path DRAMA3_MODEL=/path/to/model.gguf just demo-install-drama-3
Output demos/install-drama-3.gif
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1300
Set Height 620
Set Padding 14
Set Framerate 15
Set Theme "Dracula"
Set WaitTimeout 180s
Hide
Type "clear; demos/fixtures/drama3-install.sh" Enter
Wait+Screen /navigate/
Down@120ms 7
Enter
Sleep 1500ms
Type "4"
Sleep 1500ms
Show
Sleep 1s
Down
Sleep 1s
Enter
Sleep 2s
Down@400ms 2
Sleep 2500ms
Enter
Wait+Screen /Drama 3 is ready/
Sleep 4s
Hide
Ctrl+C
Sleep 1s
