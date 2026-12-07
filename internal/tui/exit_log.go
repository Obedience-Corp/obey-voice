package tui

import (
	"log"
	"os"
	"os/signal"
	"syscall"
)

// A quit tears down cleanly and leaves no stack, so without these lines an
// unwanted exit cannot be told from a crash.
func logExit(cause string) {
	log.Printf("obey-voice: exit: %s", cause)
}

// logExitSignals only records: Bubble Tea is what acts on these signals.
func logExitSignals() func() {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case sig := <-signals:
				logExit("signal " + sig.String())
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
		<-finished
	}
}
