# Sound from another computer

[Back to docs](README.md)

`obey-voice connect <computer>` ([Obey Voice on another computer](host.md)) opens
a conversation that runs on another of your computers. You talk to it and hear
it at the computer you are at: that one's microphone and speaker are used, and
never those of the computer the conversation runs on.

```bash
obey-voice connect desk          # Talk
obey-voice connect desk --text   # Type only. No microphone is opened
```

From the app, choose **Connect to another computer**. **Talk and listen here**
and **Remove echo** are on that screen.

## What runs where

| Here, at the computer you are at | There, on the computer it runs on |
|---|---|
| Microphone, and echo removal | Speech recognition, end of sentence, name listening |
| Playback, and what it has really played | The model, each persona's own voice, when to stop |

- **Devices.** The microphone and speaker are those chosen in Obey Voice's
  settings on the computer you are at. Settings inside the conversation belong
  to the other computer, so its device rows are off there. **Volume** works in
  both, and the two multiply.
- **Interrupting by voice** needs two things: **Voice barge-in** in the
  conversation's settings, and the **voice front end** (echo removal) in the
  settings of the computer you are at. Without echo removal the conversation
  does not listen while it speaks, and says so once. Esc stops a reply
  either way.
- **The talk key** that works from any app is held on the computer the
  conversation runs on, so it is off. Ctrl+G in the window works.
- **Adding a voice** by recording a sample records at the computer the
  conversation runs on, so it is refused.

## When the network goes

The rest of the reply being spoken is text. While no computer is connected,
replies are text and nothing is heard. The window and the sound both reconnect
by themselves, and the next reply is spoken.

One window has a conversation's sound at a time: the one opened last. Another
closes its microphone and stays a window to read and type in. It does not take
the sound back by itself; connect again there to have it.

Microphone sound the network held up for more than a second is dropped rather
than heard late.

## Protocol

Sound has a second connection to the same conversation, so that a picture never
delays it. It carries the lines of `internal/agentlink`, one JSON object each;
`internal/agentlink/sound.go` defines them and `internal/linksound` is both
ends. Sound is S16LE mono in base64.

| Direction | Line | Meaning |
|---|---|---|
| to the conversation | `sound` `{protocol, echo_removed, client, resume}` | Ask for the sound. The newest has it, but `resume` does not take it from another `client` |
| to the device | `seat` `{volume}` | It is yours: open the microphone now, and not before |
| to the conversation | `sound_mic` `{pcm, at}` | Microphone at 16 kHz. `at` is a clock of the device's own, in ms. With echo removal also `gain` and `near_end`, and `raw` and `residual` around its own speech |
| to the device | `play` `{id, rate, pcm, end}` | A piece of sound `id`. Sounds play in order |
| to the conversation | `sound_played` `{id, what, text, underruns}` | `started`, `finished`, or `failed` with why. Nothing is reported of a stopped sound |
| to the device | `stop` `{id}` | Silence that sound now, or everything without `id` |
| to the device | `volume` `{volume}` | The conversation's level has changed |
| to the conversation | `sound_notice` `{text}` | What is wrong with the device's sound, shown in the chat |
| to the device | `seat_lost` | Another window has the sound: close the microphone |
| to the device | `error` | Refused: the conversation is typed only |

A reply has started and finished when the device says so. At most about two
seconds of a reply are sent ahead of being played, and `stop` overtakes what is
still waiting to be sent. A device that reports nothing for six seconds after a
sound should have ended is cut off.

## Testing without a microphone

Two hidden flags of `connect` put files in place of the microphone and speaker.
Everything else, echo removal and timing included, is the real thing.

```bash
obey-voice connect desk --sound-script talk.script --sound-out out
```

```text
# talk.script begins when the microphone opens
wait 8s
say question.wav
wait speaking
wait quiet 3s
echo 0.2
```

`say` speaks a WAV file. `wait` takes a time, `speaking`, or `quiet` and a time.
`mark` writes a name in the log. `echo` has the microphone hear the speaker that
loud. `out` gets `mic.wav` and `speaker.wav`, which start together and keep time
with each other, and `log.jsonl`, whose times are from the same moment.

`just demo-connected-sound` makes a video of such a conversation, with its sound.

`TestLiveSound` in `cmd/obey-voice/cmd` holds the same kind of conversation in
one process, with or without a link, to compare the two.
