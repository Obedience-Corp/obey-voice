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

What it does not do yet: the application started this way still calls itself
Obey Voice, answers to `obey-voice` in its help text, and keeps its settings,
sessions and models in Obey Voice's directories. Naming and product defaults
are the next changes to this package.

For the engine without any interface, where the program brings its own, see
[`examples/embed`](../embed) and `pkg/voiceagent`.

Like `pkg/voiceagent`, `pkg/voiceapp` makes no API stability promise yet.
