# Starting the whole application from another program

`pkg/voiceapp` is the Obey Voice application as one call: the terminal app
with its launcher, settings, personas and sessions, and every command.

```go
package main

import (
    "os"

    "github.com/Obedience-Corp/obey-voice/pkg/voiceapp"
)

func main() { os.Exit(voiceapp.Main()) }
```

That is all of `main.go` here, and all of `cmd/obey-voice/main.go` too. This
directory is a separate module so that it can import nothing internal, which
is what a program in another repository is held to. `pkg/voiceapp`'s tests
build it and check that it behaves as `obey-voice` does.

```sh
cd examples/app
go build -o app . && ./app --help
```

What it is for: a product that is the Obey Voice terminal app under its own
name and with its own defaults, without copying the application's code.

A product gives its own name with `voiceapp.Run`, as [`examples/product`](../product)
does. It then has its own command name, its own header in the launcher and in
`--help`, and its own directories for settings, sessions, personas and models,
sharing none of Obey Voice's:

```go
func main() {
    os.Exit(voiceapp.Run(voiceapp.Product{
        Name: "Example Voice", Slug: "example-voice", Command: "example",
        Tagline: "an example product",
    }))
}
```

A product can also bring its own cast and settings, as `examples/product` does:

- `Personas` and `DefaultPersona`: the product's persona profiles. With them, a
  new install has only those; none of Obey Voice's personas are offered.
- `Prompts`: the product's prompt documents, at least one per persona, with
  `persona.yaml` being the persona an install starts with.
- `Defaults`: default settings by config key. They sit above Obey Voice's
  built-in defaults and below what the user sets, so a product arrives
  configured and stays adjustable.

- `Tools`: the product's own tools, as Go functions the model can call beside
  the built-in ones. A tool runs without the user being asked. A user adds
  more as YAML files in the install's `tools` folder; see
  [Custom tools](../../docs/configuration.md#custom-tools-ollama).

Under a product, the built-in prompt documents name the product wherever they
named Obey Voice.

A product whose assistant answers to its name sets `name_summon_enabled` in
its `Defaults`, and `StayAwake` to make the name a wake word and not a
password: once addressed, the assistant stays in the conversation without the
name, and goes back to answering only to its name after that long with nothing
going on.

A product that is one assistant and nothing else sets `ChatOnly`: it opens
straight into the conversation, with no launcher menu, and leaving the
conversation leaves the program. `ChatCommands` names the slash commands the
conversation keeps; `/help` and `/quit` are always there.

A product with its own look sets `Palette`: hex colours by what each is used
for (`Accent`, `User`, `Agent`, `Text`, `Dim`, `Hearing` and so on). The
conversation and command output are painted in them. A role left empty keeps
Obey Voice's colour, and the terminal's own background is never repainted.

Every product downloads its models into the same folder,
`~/.cache/obey-voice/models`, so a second product on a machine downloads
nothing the first already has. Each product records the models it needs in its
install folder, and `models clean` keeps what any of them recorded.

What that does not change yet: many messages inside the application still say
"Obey Voice" or tell the user to run an `obey-voice` command, environment
variables are still `OBEY_VOICE_*`, the settings screen offers everything
Obey Voice's does, and the built-in skill that explains how to configure Obey
Voice is still offered to the model by name unless the product's defaults turn
skills off.

A program that embeds `pkg/voiceagent` without the application can make the
same choice with `config.SetProduct`, first thing in `main`, to stop sharing
Obey Voice's install directory and model cache.

For the engine without any interface, where the program brings its own, see
[`examples/embed`](../embed) and `pkg/voiceagent`.

Like `pkg/voiceagent`, `pkg/voiceapp` makes no API stability promise yet.
