package tui

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestExitCauseIsLogged(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	err := runPrograms(&config.Config{}, nil, nil, false, func(app App) (tea.Model, error) {
		model, _ := app.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		return model, errors.New("input closed")
	})
	if err == nil {
		t.Fatal("want the program error")
	}
	for _, want := range []string{"exit: ctrl+c", "exit: program error: input closed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("log missing %q:\n%s", want, out.String())
		}
	}
}
