//go:build !windows

package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/meeting"
)

// standInMeeting makes a "meeting" whose ID is what it was called and how much
// sound it had. The title says what goes wrong.
func standInMeeting(dir string) int {
	about, err := ReadAbout(dir)
	if err != nil {
		return 1
	}
	info, err := os.Stat(filepath.Join(dir, SoundName))
	if err != nil {
		return 1
	}
	fmt.Println("noise of a library")
	fmt.Println(StepTranscript)
	tried := filepath.Join(dir, "tried")
	_, err = os.Stat(tried)
	first := err != nil
	_ = os.WriteFile(tried, nil, 0o600)
	switch {
	case about.Title == "slow" && first:
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 1
	case about.Title == "fails" && first:
		fmt.Fprintln(os.Stderr, "that model is not installed")
		return 1
	}
	if WriteWritten(dir, Written{Meeting: fmt.Sprintf("%s-%d.meeting", about.Title, info.Size())}) != nil {
		return 1
	}
	return 0
}

// standInListener hears "stop" in the bytes of a recording, and leaves "over"
// when it was told to end.
func standInListener(dir string) int {
	about, err := ReadAbout(dir)
	if err != nil || about.Title == "nobody can listen" {
		return 1
	}
	go func() {
		for ; ; time.Sleep(10 * time.Millisecond) {
			sound, _ := os.ReadFile(filepath.Join(dir, SoundName))
			if at := bytes.Index(sound, []byte("stop")); at >= 0 {
				fmt.Println("noise of a library")
				fmt.Printf("%s%d\n", HeardStop, at)
				return
			}
		}
	}()
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = os.WriteFile(dir+"-over", nil, 0o600)
	return 0
}

func standInMeetings(dir string) *Meetings {
	return &Meetings{
		Dir:    dir,
		Write:  func(dir string) *exec.Cmd { return exec.Command(os.Args[0], "meeting", dir) },
		Listen: func(dir string) *exec.Cmd { return exec.Command(os.Args[0], "listen", dir) },
		List:   func(context.Context) ([]Meeting, error) { return []Meeting{{ID: "one.meeting", Title: "One"}}, nil },
		Show: func(_ context.Context, id string) (Meeting, []meeting.Line, error) {
			if id != "one.meeting" {
				return Meeting{}, nil, os.ErrNotExist
			}
			return Meeting{ID: id}, []meeting.Line{{Kind: meeting.LineSaid, Text: "Hello"}}, nil
		},
	}
}

func (c *Client) recording(t *testing.T, method, path string, body any) (Recording, error) {
	t.Helper()
	var got Recording
	err := call(t.Context(), c.server, c.host, method, "/v1/recordings/"+path, body, &got)
	return got, err
}

func (c *Client) sound(t *testing.T, id string, at int, data []byte) (Recording, error) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("https://%s/v1/recordings/%s/sound?at=%d", c.host.Address, id, at), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+c.host.Token)
	response, err := c.server.Do(r)
	if err != nil {
		return Recording{}, err
	}
	defer response.Body.Close()
	var got Recording
	return got, answered(response, &got)
}

func (c *Client) until(t *testing.T, id, state string) Recording {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		// Fewer requests than the host allows an address.
		time.Sleep(300 * time.Millisecond)
		got, err := c.recording(t, http.MethodGet, id, nil)
		if err == nil && got.State == state {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("it is %+v, %v, not %s", got, err, state)
		}
	}
}

func about(title string, bytes int64) About {
	return About{Title: title, Started: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Bytes: bytes}
}

const aRecording = "recording-1"

func TestARecordingArrivesInPiecesAndBecomesAMeeting(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	if _, err := tablet.sound(t, aRecording, 0, []byte("ab")); err == nil {
		t.Fatal("sound was taken for a recording nobody described")
	}
	// While it is recorded nobody knows how long it gets.
	if got, err := tablet.recording(t, http.MethodPut, aRecording, about("talk", 0)); err != nil || got.State != Receiving {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, piece := range []struct {
		at   int
		data string
		want int64
	}{
		{0, "0123", 4},
		{0, "0123", 4},   // its answer was lost, and it came again
		{2, "234567", 8}, // it overlaps
		{12, "xx", 8},    // something is missing before it
	} {
		got, err := tablet.sound(t, aRecording, piece.at, []byte(piece.data))
		if err != nil || got.Received != piece.want {
			t.Fatalf("%+v at %d: %+v, %v", piece.data, piece.at, got, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(r.recorder.folder(tablet.host.DeviceID, aRecording), SoundName)); err != nil || string(data) != "01234567" {
		t.Fatalf("kept %q, %v", data, err)
	}
	if _, err := tablet.recording(t, http.MethodPut, aRecording, about("talk", 10)); err != nil {
		t.Fatal(err)
	}
	// No more than it said there is.
	if got, err := tablet.sound(t, aRecording, 8, []byte("89zzzz")); err != nil || got.Received != 10 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got := tablet.until(t, aRecording, Done); got.Meeting != "talk-10.meeting" || got.Received != 10 {
		t.Errorf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(r.recorder.folder(tablet.host.DeviceID, aRecording), SoundName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its sound is kept twice: %v", err)
	}
	// Telling it again, because the answer was lost, makes no second meeting.
	if got, err := tablet.recording(t, http.MethodPut, aRecording, about("talk", 10)); err != nil || got.State != Done {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestARecordingIsToldToStop(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	dir := r.recorder.folder(tablet.host.DeviceID, aRecording)
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(350 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("never: " + what)
			}
		}
	}
	talk := about("talk", 0)
	// A device that would not end it has nobody listening.
	if got, err := tablet.recording(t, http.MethodPut, aRecording, talk); err != nil || got.Listening {
		t.Fatalf("%+v, %v", got, err)
	}
	talk.Stoppable = true
	if got, err := tablet.recording(t, http.MethodPut, aRecording, talk); err != nil || !got.Listening || got.StopAtMS != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := tablet.sound(t, aRecording, 0, []byte("0123stop")); err != nil {
		t.Fatal(err)
	}
	eventually("it is told to stop", func() bool {
		got, err := tablet.recording(t, http.MethodGet, aRecording, nil)
		return err == nil && got.StopAtMS == 4
	})
	if !SaidToStop(dir) {
		t.Error("the meeting is not told how it ended")
	}
	talk.Bytes = 8
	if got, err := tablet.recording(t, http.MethodPut, aRecording, talk); err != nil || got.Listening {
		t.Errorf("%+v, %v", got, err)
	}
	eventually("the listener ends", func() bool {
		_, err := os.Stat(dir + "-over")
		return err == nil
	})

	// One that cannot listen is not begun again and again.
	deaf := about("nobody can listen", 0)
	deaf.Stoppable = true
	if _, err := tablet.recording(t, http.MethodPut, "recording-2", deaf); err != nil {
		t.Fatal(err)
	}
	eventually("it says that nobody listens", func() bool {
		got, err := tablet.recording(t, http.MethodPut, "recording-2", deaf)
		return err == nil && !got.Listening
	})
}

func TestARecordingIsItsDevicesOwn(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	phone, _ := r.granted(t, "phone")
	if _, err := tablet.recording(t, http.MethodPut, aRecording, about("talk", 0)); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		_, err := phone.recording(t, method, aRecording, nil)
		wantRefusal(t, err, http.StatusNotFound, CodeNoRecording)
	}
	stranger, _ := r.paired(t, "stranger")
	_, err := stranger.recording(t, http.MethodPut, aRecording, about("talk", 0))
	wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)

	for _, id := range []string{"..%2f..%2fsettings", "short", strings.Repeat("a", 65), "Upper-case-id"} {
		_, err := tablet.recording(t, http.MethodPut, id, about("talk", 0))
		wantRefusal(t, err, http.StatusBadRequest, "")
	}
	if _, err := tablet.recording(t, http.MethodDelete, aRecording, nil); err != nil {
		t.Fatal(err)
	}
	_, err = tablet.recording(t, http.MethodGet, aRecording, nil)
	wantRefusal(t, err, http.StatusNotFound, CodeNoRecording)
}

func TestWhatADeviceSaysOfARecordingIsChecked(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	for name, change := range map[string]func(*About){
		"no time":      func(a *About) { a.Started = time.Time{} },
		"too long":     func(a *About) { a.Bytes = mostSound + 1 },
		"unknown mark": func(a *About) { a.Marks = []Mark{{Kind: "routed"}} },
	} {
		said := about("talk", 0)
		change(&said)
		_, err := tablet.recording(t, http.MethodPut, aRecording, said)
		if refusal, ok := errors.AsType[*Refusal](err); !ok || refusal.Status != http.StatusBadRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAFailedRecordingKeepsItsSoundAndIsTriedAgain(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	if _, err := tablet.recording(t, http.MethodPut, aRecording, about("fails", 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := tablet.sound(t, aRecording, 0, []byte("0123")); err != nil {
		t.Fatal(err)
	}
	if got := tablet.until(t, aRecording, Failed); got.Error != "that model is not installed" || got.Received != 4 {
		t.Fatalf("%+v", got)
	}
	if _, err := tablet.recording(t, http.MethodPost, aRecording+"/again", nil); err != nil {
		t.Fatal(err)
	}
	if got := tablet.until(t, aRecording, Done); got.Meeting != "fails-4.meeting" || got.Error != "" {
		t.Errorf("%+v", got)
	}
}

// The host is turned off, or replaced by an update, in the middle of it.
func TestTheNextHostGoesOn(t *testing.T) {
	dir := t.TempDir()
	r := startIn(t, dir)
	tablet, known := r.granted(t, "tablet")
	if _, err := tablet.recording(t, http.MethodPut, "half-of-it", about("half", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := tablet.sound(t, "half-of-it", 0, []byte("0123")); err != nil {
		t.Fatal(err)
	}
	if _, err := tablet.recording(t, http.MethodPut, aRecording, about("slow", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := tablet.sound(t, aRecording, 0, []byte("01")); err != nil {
		t.Fatal(err)
	}
	if got := tablet.until(t, aRecording, Working); got.Step != StepTranscript {
		t.Errorf("%+v", got)
	}
	if r.RefuseIfIdle() || !r.Busy() {
		t.Error("idle in the middle of a meeting")
	}
	r.stop()

	next := startIn(t, dir)
	known.Address = next.address
	tablet = client(t, known)
	if got := tablet.until(t, aRecording, Done); got.Meeting != "slow-2.meeting" {
		t.Errorf("%+v", got)
	}
	if got, err := tablet.recording(t, http.MethodGet, "half-of-it", nil); err != nil || got.State != Receiving || got.Received != 4 {
		t.Errorf("%+v, %v", got, err)
	}
}

// What came before a connection broke is kept, and the device goes on there.
func TestABrokenConnectionLosesNothingThatCame(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	if _, err := tablet.recording(t, http.MethodPut, aRecording, about("talk", 0)); err != nil {
		t.Fatal(err)
	}
	read, write := io.Pipe()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+r.address+"/v1/recordings/"+aRecording+"/sound?at=0", read)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+tablet.host.Token)
	go func() {
		_, _ = write.Write(bytes.Repeat([]byte("s"), 300_000))
		time.Sleep(200 * time.Millisecond)
		_ = write.CloseWithError(net.ErrClosed)
	}()
	if response, err := tablet.server.Do(request); err == nil {
		_ = response.Body.Close()
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		got, err := tablet.recording(t, http.MethodGet, aRecording, nil)
		if err == nil && got.Received == 300_000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	// The piece that broke off may still be put away: a device tries again.
	got, err := tablet.sound(t, aRecording, 300_000, []byte("end"))
	for refused := (*Refusal)(nil); errors.As(err, &refused) && refused.Status == http.StatusServiceUnavailable; time.Sleep(300 * time.Millisecond) {
		got, err = tablet.sound(t, aRecording, 300_000, []byte("end"))
	}
	if err != nil || got.Received != 300_003 {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestMeetingsAreListedAndShown(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	var all meetingList
	if err := call(t.Context(), tablet.server, tablet.host, http.MethodGet, "/v1/meetings", nil, &all); err != nil || len(all.Meetings) != 1 {
		t.Fatalf("%+v, %v", all, err)
	}
	var one json.RawMessage
	if err := call(t.Context(), tablet.server, tablet.host, http.MethodGet, "/v1/meetings/one.meeting", nil, &one); err != nil {
		t.Fatal(err)
	}
	var text meetingText
	if err := json.Unmarshal(one, &text); err != nil || text.ID != "one.meeting" || len(text.Lines) != 1 || text.Lines[0].Text != "Hello" {
		t.Errorf("%s, %v", one, err)
	}
	for _, id := range []string{"two.meeting", "..%2fone.meeting", "one"} {
		err := call(t.Context(), tablet.server, tablet.host, http.MethodGet, "/v1/meetings/"+id, nil, &one)
		if _, ok := errors.AsType[*Refusal](err); !ok {
			t.Errorf("%s: %v", id, err)
		}
	}
}
