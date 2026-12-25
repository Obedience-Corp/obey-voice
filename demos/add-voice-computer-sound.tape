# Personas form: add a Drama 3 voice from what the computer plays.
# The real screen with a simulated sound, recogniser and speaker, and a
# throwaway voice folder. Nothing is recorded or played.
# Run from repo root: just demo-add-voice
Output demos/add-voice-computer-sound.gif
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
Sleep 2s
Type "a"
Sleep 2s
Down
Sleep 1500ms
Enter
Sleep 4s
Enter
Sleep 5s
Enter
Sleep 4s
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
Hide
Ctrl+C
Sleep 500ms
