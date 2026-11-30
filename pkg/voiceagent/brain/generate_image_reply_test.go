package brain

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/imagegen"
)

var pictureTurn = StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect}

func drawCall(prompt string) api.ToolCall {
	return named(generateImageToolName, map[string]any{"prompt": prompt})
}

// pictureBrain is controlModel with gen as its picture maker and a work
// directory the reply's pictures resolve against.
func pictureBrain(t *testing.T, gen imagegen.Generator, rounds ...[]api.ChatResponse) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	o, sent := controlModel(t, rounds...)
	usePictureMaker(t, o, gen)
	return o, sent
}

func usePictureMaker(t *testing.T, o *OllamaBrain, gen imagegen.Generator) {
	t.Helper()
	o.cfg.VoiceJobControl = false
	o.cfg.WorkDir, o.cfg.WorkDirSource = o.workDir, "test"
	orig := newImageGenerator
	newImageGenerator = func(*config.Config) imagegen.Generator { return gen }
	t.Cleanup(func() { newImageGenerator = orig })
}

// madeFiles are the pictures saved in the brain's work directory.
func madeFiles(t *testing.T, o *OllamaBrain) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(o.workDir, "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// showsOnce asserts text has exactly one picture line for each file.
func showsOnce(t *testing.T, text string, files []string) {
	t.Helper()
	if len(files) == 0 {
		t.Fatal("no picture was saved")
	}
	for _, f := range files {
		if n := strings.Count(text, "](<"+f+">)"); n != 1 {
			t.Errorf("picture %s is shown %d times in %q", filepath.Base(f), n, text)
		}
	}
}

func lastAssistant(t *testing.T, o *OllamaBrain) string {
	t.Helper()
	for i := len(o.history) - 1; i >= 0; i-- {
		if m := o.history[i]; m.Role == "assistant" && len(m.ToolCalls) == 0 {
			return m.Content
		}
	}
	t.Fatal("no assistant reply in history")
	return ""
}

// A model that announces the picture without copying its line still shows
// it: the reply ends on the line, which is recorded with it.
func TestAnnouncedPictureIsShownWithoutItsLine(t *testing.T) {
	o, sent := pictureBrain(t, &fakeGenerator{}, calls(drawCall("a red kite over a beach")), says("Here it is."))
	turn := runRoutedTurn(t, o, "Draw a red kite over a beach.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	files := madeFiles(t, o)
	showsOnce(t, turn.answer, files)
	if !strings.HasPrefix(turn.answer, "Here it is.\n\n![") {
		t.Errorf("answer = %q, want the reply then the picture on its own line", turn.answer)
	}
	showsOnce(t, lastAssistant(t, o), files)
	if n := len(sent()); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
}

// A request to put the picture in the chat holds the reply for the image
// check. The added line satisfies it, so there is no retry and no apology.
func TestPictureAskedForInTheChatIsShownWithoutARetry(t *testing.T) {
	o, sent := pictureBrain(t, &fakeGenerator{}, calls(drawCall("a lighthouse at dusk")), says("Here's the picture."))
	turn := runRoutedTurn(t, o, "Put a picture of a lighthouse at dusk in the chat.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	showsOnce(t, turn.answer, madeFiles(t, o))
	if n := len(sent()); n != 2 {
		t.Errorf("requests = %d, want 2: the reply was retried", n)
	}
}

// Two pictures made in one turn are both shown.
func TestEveryPictureOfTheTurnIsShown(t *testing.T) {
	o, _ := pictureBrain(t, &fakeGenerator{}, calls(drawCall("a blue door"), drawCall("a green door")), says("Two doors."))
	turn := runRoutedTurn(t, o, "Draw a blue door and a green door.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	files := madeFiles(t, o)
	if len(files) != 2 {
		t.Fatalf("saved %d pictures, want 2", len(files))
	}
	showsOnce(t, turn.answer, files)
}

// A model that copies the line, however loosely, is not given a second one.
func TestPictureTheReplyShowsIsNotAddedAgain(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	o, _ := toolModel(t, false, func(w http.ResponseWriter, n int, req api.ChatRequest) {
		reply := toolResponse([]api.ToolCall{drawCall("a paper boat")})
		if n > 1 {
			result := req.Messages[len(req.Messages)-1].Content
			line := result[strings.Index(result, "![") : strings.Index(result, ">)")+2]
			// Loosely copied: another caption, the path without brackets.
			path := line[strings.Index(line, "(<")+2 : len(line)-2]
			reply = answerResponse("Done.\n![boat](" + path + ")")
		}
		_ = json.NewEncoder(w).Encode(reply)
	})
	usePictureMaker(t, o, &fakeGenerator{})
	turn := runRoutedTurn(t, o, "Draw a paper boat.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	files := madeFiles(t, o)
	if n := strings.Count(turn.answer, filepath.Base(files[0])); n != 1 {
		t.Fatalf("answer names the picture %d times: %q", n, turn.answer)
	}
}

// A model that writes the picture's caption where its line belongs has
// finished its reply: the line is added and nothing more is asked of it.
func TestPictureReplyEndingOnItsCaptionIsComplete(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	o, sent := toolModel(t, false, func(w http.ResponseWriter, n int, req api.ChatRequest) {
		reply := toolResponse([]api.ToolCall{drawCall("a paper boat on a still pond")})
		switch {
		case n == 2:
			result := req.Messages[len(req.Messages)-1].Content
			caption := result[strings.Index(result, "![")+2 : strings.Index(result, "](<")]
			reply = answerResponse("Want to see more?\n\n" + caption)
		case n > 2:
			reply = answerResponse("And more.")
		}
		_ = json.NewEncoder(w).Encode(reply)
	})
	usePictureMaker(t, o, &fakeGenerator{})
	turn := runRoutedTurn(t, o, "Draw a paper boat on a still pond.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	showsOnce(t, turn.answer, madeFiles(t, o))
	if got := lastAssistant(t, o); strings.Contains(got, "[incomplete response]") {
		t.Errorf("reply was recorded as cut off: %q", got)
	}
	if n := len(sent()); n != 2 {
		t.Errorf("requests = %d, want 2: the reply was asked to continue", n)
	}
}

// A picture that was not made adds nothing.
func TestFailedPictureAddsNoLine(t *testing.T) {
	gen := &fakeGenerator{err: errors.New("the picture maker is not answering")}
	o, _ := pictureBrain(t, gen, calls(drawCall("a windmill")), says("The picture maker is down."))
	turn := runRoutedTurn(t, o, "Draw a windmill.", pictureTurn)
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	if strings.Contains(turn.answer, "![") {
		t.Fatalf("answer = %q, want no picture line", turn.answer)
	}
}

// The blocking path shows the picture the same way.
func TestBlockingReplyShowsThePicture(t *testing.T) {
	o, _ := pictureBrain(t, &fakeGenerator{}, calls(drawCall("an orange tent")), says("Here it is."))
	answer, err := o.ThinkFull(t.Context(), "Draw an orange tent.", pictureTurn)
	if err != nil {
		t.Fatal(err)
	}
	files := madeFiles(t, o)
	showsOnce(t, answer, files)
	showsOnce(t, lastAssistant(t, o), files)
}
