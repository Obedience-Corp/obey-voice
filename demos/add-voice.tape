# Personas form: add a Drama 3 voice by reading a script aloud.
# The real screen with a simulated microphone, recogniser and speaker, and a
# throwaway voice folder. Nothing is recorded or played.
# Run from repo root: just demo-add-voice
Output demos/add-voice.gif
Set Shell "bash"
Set FontFamily "JetBrainsMono Nerd Font"
Set FontSize 16
Set Width 1100
Set Height 820
Set Padding 14
Set Framerate 15
Set TypingSpeed 90ms
Set Theme "Dracula"
Hide
Type "env OBEY_VOICE_ADD_VOICE_DEMO=1 OBEY_VOICE_COLOR_PROFILE=truecolor ./bin/add-voice.test -test.run '^TestAddVoiceDemo$'" Enter
Sleep 1500ms
Show
Sleep 2500ms
Type "a"
Sleep 2500ms
Enter
Sleep 1500ms
Right
Sleep 800ms
Down
Sleep 500ms
Right
Sleep 700ms
Right
Sleep 3500ms
Enter
Sleep 5s
Enter
Sleep 4500ms
Type "p"
Sleep 1200ms
Down
Sleep 700ms
Type "p"
Sleep 1200ms
Up
Sleep 700ms
Enter
Sleep 2500ms
Enter
Sleep 800ms
Type "harbor"
Sleep 600ms
Down
Sleep 500ms
Space
Sleep 1200ms
Enter
Sleep 3s
Enter
Sleep 3s
Hide
Ctrl+C
Sleep 500ms
