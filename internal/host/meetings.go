package host

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/meeting"
)

// Meetings is the meetings of this computer, and how one that was recorded on
// a device becomes one of them.
type Meetings struct {
	// Dir is where recordings wait.
	Dir string
	// Write is the process that makes a meeting of the recording in a folder.
	// Each line it prints is one of Steps, what it does now. It leaves a Written there, and
	// starts over when it is run again without one. It must end when its
	// standard input closes.
	Write func(dir string) *exec.Cmd
	// List is the newest meetings first, and Show one of them.
	List func(context.Context) ([]Meeting, error)
	Show func(ctx context.Context, id string) (Meeting, []meeting.Line, error)
}

// Meeting is one that is on this computer.
type Meeting struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Started  time.Time `json:"started_at"`
	Seconds  int64     `json:"seconds"`
	Speakers int       `json:"speakers,omitempty"`
	// Said is how many times somebody spoke.
	Said int `json:"said"`
	// Open is a meeting without an end: one that is being recorded, or whose
	// recording was cut short.
	Open bool `json:"open,omitempty"`
}

// About is what a device says of a recording. It can say it again, with more.
type About struct {
	Title   string    `json:"title,omitempty"`
	Started time.Time `json:"started_at"`
	// Source is the kind of device, such as ios.
	Source string `json:"source,omitempty"`
	Marks  []Mark `json:"marks,omitempty"`
	// Bytes is how much sound there is in all, once the recording is over:
	// 16 kHz, one channel, signed 16 bits, the low byte first.
	Bytes int64 `json:"bytes,omitempty"`
}

// Mark is a moment a person marked while recording, or where the recording was
// interrupted.
type Mark struct {
	// Kind is note, bookmark, pause or resume.
	Kind string `json:"kind"`
	AtMS int64  `json:"at_ms"`
	Text string `json:"text,omitempty"`
}

// Recording is how far a device's recording has come.
type Recording struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Step is what is done with it now, while State is Working.
	Step string `json:"step,omitempty"`
	// Received is how many bytes of its sound are here. The device goes on
	// from there.
	Received int64 `json:"received"`
	Written
}

// What a Recording's State is.
const (
	Receiving = "receiving"
	Waiting   = "waiting" // all of it is here
	Working   = "working"
	Done      = "done"
	Failed    = "failed" // its sound is kept, and it can be tried again
)

// Steps are the parts of making a meeting.
var Steps = []string{StepSound, StepTranscript, StepSpeakers}

// What a Recording's Step is.
const (
	StepSound      = "sound"
	StepTranscript = "transcript"
	StepSpeakers   = "speakers"
)

// Written is what became of a recording.
type Written struct {
	// Meeting is the ID of the meeting made of it.
	Meeting string `json:"meeting,omitempty"`
	// Note is something that did not work and did not keep the meeting from
	// being made.
	Note  string `json:"note,omitempty"`
	Error string `json:"problem,omitempty"`
}

// Files of a recording.
const (
	aboutName   = "about.json"
	SoundName   = "sound.pcm"
	writtenName = "written.json"
)

const (
	// mostSound is the longest recording: twelve hours.
	mostSound = 12 * 3600 * 32000
	// mostAtOnce is how much sound one request carries.
	mostAtOnce = 16 << 20
	mostMarks  = 2000
	// quietFor is how long a device may send nothing in the middle of it.
	quietFor = 30 * time.Second
	// writtenKept is how long a device can still ask what became of one.
	writtenKept = 60 * 24 * time.Hour
)

var recordingID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{7,63}$`)

// ReadAbout and WriteWritten are for the process that makes the meeting.
func ReadAbout(dir string) (about About, err error) {
	err = readFile(filepath.Join(dir, aboutName), &about)
	return about, err
}

// WriteWritten says what became of the recording in dir.
func WriteWritten(dir string, w Written) error {
	return writeFile(filepath.Join(dir, writtenName), w)
}

func readFile(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// writeFile puts a whole file in the place of the one before.
func writeFile(path string, what any) error {
	data, err := json.Marshal(what)
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600 from the start.
	f, err := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// recorder takes in recordings, and has one after the other made a meeting.
type recorder struct {
	Meetings
	logs string
	wake chan struct{}

	mu sync.Mutex
	// taking are the recordings whose sound is coming in now.
	taking map[string]bool
	last   time.Time // sound came in
	at     string    // the recording being worked on
	step   string
}

func newRecorder(m Meetings, logs string) *recorder {
	return &recorder{Meetings: m, logs: logs, wake: make(chan struct{}, 1), taking: map[string]bool{}}
}

func (r *recorder) folder(device, id string) string { return filepath.Join(r.Dir, device, id) }

// recordingOf reads how far a recording has come off its folder, which is all
// that is known of it: the host may have been started again since.
func (r *recorder) recordingOf(dir string) (Recording, error) {
	about, err := ReadAbout(dir)
	if err != nil {
		return Recording{}, err
	}
	out := Recording{ID: filepath.Base(dir), State: Receiving}
	if info, err := os.Stat(filepath.Join(dir, SoundName)); err == nil {
		out.Received = info.Size()
	}
	r.mu.Lock()
	working, step := r.at == dir, r.step
	r.mu.Unlock()
	if working {
		out.State, out.Step = Working, step
		return out, nil
	}
	switch err := readFile(filepath.Join(dir, writtenName), &out.Written); {
	case err == nil && out.Error != "":
		out.State = Failed
	case err == nil:
		// Its sound is gone from here: the meeting has it.
		out.State, out.Received = Done, about.Bytes
	case about.Bytes > 0 && out.Received >= about.Bytes:
		out.State = Waiting
	}
	return out, nil
}

// busy is whether a recording is coming in or being worked on.
func (r *recorder) busy() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at != "" || len(r.taking) > 0 || time.Since(r.last) < quietFor
}

func (r *recorder) look() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// waiting is the recording to work on next: the one that began first.
func (r *recorder) waiting() string {
	dirs, _ := filepath.Glob(filepath.Join(r.Dir, "*", "*"))
	var next string
	var began time.Time
	for _, dir := range dirs {
		if got, err := r.recordingOf(dir); err != nil || got.State != Waiting {
			continue
		}
		about, err := ReadAbout(dir)
		if err == nil && (next == "" || about.Started.Before(began)) {
			next, began = dir, about.Started
		}
	}
	return next
}

// forget drops the sound of recordings that became meetings, and everything
// that is kept of those that did long ago.
func (r *recorder) forget() {
	files, _ := filepath.Glob(filepath.Join(r.Dir, "*", "*", writtenName))
	for _, file := range files {
		var w Written
		info, err := os.Stat(file)
		if err != nil || readFile(file, &w) != nil || w.Error != "" {
			continue
		}
		if time.Since(info.ModTime()) > writtenKept {
			_ = os.RemoveAll(filepath.Dir(file))
		} else {
			_ = os.Remove(filepath.Join(filepath.Dir(file), SoundName))
		}
	}
}

// run makes meetings until ctx ends. What it was at then is begun again by the
// next host.
func (r *recorder) run(ctx context.Context) {
	r.forget()
	for ctx.Err() == nil {
		dir := r.waiting()
		if dir == "" {
			select {
			case <-ctx.Done():
			case <-r.wake:
			}
			continue
		}
		r.set(dir, "")
		err := r.write(ctx, dir)
		var left Written
		switch {
		case readFile(filepath.Join(dir, writtenName), &left) == nil:
			if left.Error == "" {
				_ = os.Remove(filepath.Join(dir, SoundName))
			}
		case ctx.Err() == nil:
			left.Error = cmp.Or(lastLine(r.logOf(dir)), "it said nothing about why")
			if err != nil && left.Error == "it said nothing about why" {
				left.Error = err.Error()
			}
			if err := WriteWritten(dir, left); err != nil {
				// Without that it would be tried again at once, for ever.
				select {
				case <-ctx.Done():
				case <-time.After(time.Minute):
				}
			}
		}
		r.set("", "")
	}
}

func (r *recorder) set(at, step string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at, r.step = at, step
}

func (r *recorder) logOf(dir string) string {
	return filepath.Join(r.logs, "meeting-"+filepath.Base(dir)+".log")
}

func (r *recorder) write(ctx context.Context, dir string) error {
	if err := os.MkdirAll(r.logs, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(r.logOf(dir), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := r.Write(dir)
	cmd.Stderr = log
	lifeline, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	steps, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start making the meeting: %w", err)
	}
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-ended:
			return
		case <-ctx.Done():
		}
		_ = lifeline.Close()
		select {
		case <-ended:
		case <-time.After(endWait):
			_ = cmd.Process.Kill()
		}
	}()
	for lines := bufio.NewScanner(steps); lines.Scan(); {
		if slices.Contains(Steps, lines.Text()) {
			r.set(dir, lines.Text())
		}
	}
	return cmd.Wait()
}

func (s *Server) meetings(mux *http.ServeMux) {
	if s.recorder == nil {
		return
	}
	mux.HandleFunc("PUT /v1/recordings/{id}", s.allowed(s.recording(s.describe)))
	mux.HandleFunc("POST /v1/recordings/{id}/sound", s.allowed(s.recording(s.takeSound)))
	mux.HandleFunc("GET /v1/recordings/{id}", s.allowed(s.recording(func(http.ResponseWriter, *http.Request, string) error { return nil })))
	mux.HandleFunc("POST /v1/recordings/{id}/again", s.allowed(s.recording(s.again)))
	mux.HandleFunc("DELETE /v1/recordings/{id}", s.allowed(s.recording(s.drop)))
	mux.HandleFunc("GET /v1/meetings", s.allowed(s.listMeetings))
	mux.HandleFunc("GET /v1/meetings/{id}", s.allowed(s.showMeeting))
}

// CodeNoRecording: this device has no recording of that ID here.
const CodeNoRecording = "no_recording"

// errDropped is a recording that is gone because the device asked for that.
var errDropped = errors.New("dropped")

// recording does something with a recording of the device that asks, and
// answers with how far it is.
func (s *Server) recording(do func(http.ResponseWriter, *http.Request, string) error) func(http.ResponseWriter, *http.Request, Device) {
	return func(w http.ResponseWriter, r *http.Request, by Device) {
		id := r.PathValue("id")
		if !recordingID.MatchString(id) || !filepath.IsLocal(by.ID) {
			refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed recording ID"})
			return
		}
		dir := s.recorder.folder(by.ID, id)
		err := do(w, r, dir)
		var now Recording
		if err == nil {
			now, err = s.recorder.recordingOf(dir)
		}
		switch refusal, refused := errors.AsType[*Refusal](err); {
		case err == nil:
			reply(w, http.StatusOK, now)
		case errors.Is(err, errDropped):
			reply(w, http.StatusOK, struct{}{})
		case refused:
			refuse(w, refusal)
		case errors.Is(err, fs.ErrNotExist):
			refuse(w, &Refusal{Status: http.StatusNotFound, Code: CodeNoRecording, Message: s.opts.Name + " does not have that recording"})
		default:
			refuse(w, &Refusal{Status: http.StatusInternalServerError, Message: s.opts.Name + " could not keep the recording"})
		}
	}
}

func (s *Server) describe(w http.ResponseWriter, r *http.Request, dir string) error {
	bad := func(why string) error { return &Refusal{Status: http.StatusBadRequest, Message: why} }
	var about About
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&about); err != nil {
		return bad("malformed request")
	}
	switch {
	case about.Started.IsZero():
		return bad("a recording needs the time it began")
	case about.Bytes < 0 || about.Bytes > mostSound:
		return bad("a recording can be twelve hours long")
	case len(about.Marks) > mostMarks:
		return bad("too many marks")
	}
	for _, m := range about.Marks {
		if !slices.Contains([]string{"note", "bookmark", "pause", "resume"}, m.Kind) {
			return bad(fmt.Sprintf("unknown mark %q", m.Kind))
		}
	}
	if now, err := s.recorder.recordingOf(dir); err == nil && now.State != Receiving {
		// It is being made a meeting as it was described, or it is one.
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, aboutName), about); err != nil {
		return err
	}
	s.recorder.look()
	return nil
}

// takeSound adds to a recording's sound. A piece that begins before the end of
// what is here is taken from there on, and one that begins after it is not
// taken: the answer says where to go on.
func (s *Server) takeSound(w http.ResponseWriter, r *http.Request, dir string) error {
	at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil || at < 0 {
		return &Refusal{Status: http.StatusBadRequest, Message: "a piece of sound needs the place it belongs"}
	}
	about, err := ReadAbout(dir)
	if err != nil {
		return err
	}
	rec := s.recorder
	rec.mu.Lock()
	if rec.taking[dir] {
		rec.mu.Unlock()
		return &Refusal{Status: http.StatusServiceUnavailable, Message: "another piece of it is coming in"}
	}
	rec.taking[dir] = true
	rec.mu.Unlock()
	defer func() {
		rec.mu.Lock()
		delete(rec.taking, dir)
		rec.last = time.Now()
		rec.mu.Unlock()
		rec.look()
	}()
	now, err := rec.recordingOf(dir)
	if err != nil || now.State != Receiving || at > now.Received {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, SoundName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	room := int64(mostSound)
	if about.Bytes > 0 {
		room = about.Bytes
	}
	body := &patient{r.Body, http.NewResponseController(w)}
	if _, err := io.CopyN(io.Discard, body, now.Received-at); err != nil {
		return nil // no more than what is here already
	}
	// What came before the connection broke is good: it is in order.
	_, err = io.Copy(f, io.LimitReader(body, min(mostAtOnce, room-now.Received)))
	if _, full := errors.AsType[*fs.PathError](err); full {
		return &Refusal{Status: http.StatusInsufficientStorage, Message: s.opts.Name + " could not save the sound. Its disk may be full"}
	}
	return nil
}

// patient reads a request's body for as long as something comes.
type patient struct {
	io.Reader
	on *http.ResponseController
}

func (p *patient) Read(b []byte) (int, error) {
	_ = p.on.SetReadDeadline(time.Now().Add(quietFor))
	return p.Reader.Read(b)
}

func (s *Server) again(_ http.ResponseWriter, _ *http.Request, dir string) error {
	now, err := s.recorder.recordingOf(dir)
	if err != nil || now.State != Failed {
		return err
	}
	if err := os.Remove(filepath.Join(dir, writtenName)); err != nil {
		return err
	}
	s.recorder.look()
	return nil
}

// drop is the person at the device having deleted a recording. A meeting that
// was made of it stays.
func (s *Server) drop(_ http.ResponseWriter, _ *http.Request, dir string) error {
	now, err := s.recorder.recordingOf(dir)
	if err != nil {
		return err
	}
	if now.State == Working {
		return &Refusal{Status: http.StatusConflict, Message: s.opts.Name + " is writing that meeting"}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return errDropped
}

type meetingList struct {
	Meetings []Meeting `json:"meetings"`
}

type meetingText struct {
	Meeting
	Lines []meeting.Line `json:"lines"`
}

func (s *Server) listMeetings(w http.ResponseWriter, r *http.Request, _ Device) {
	all, err := s.recorder.List(r.Context())
	if err != nil {
		refuse(w, &Refusal{Status: http.StatusInternalServerError, Message: "the meetings on " + s.opts.Name + " could not be read"})
		return
	}
	reply(w, http.StatusOK, meetingList{append([]Meeting{}, all...)})
}

func (s *Server) showMeeting(w http.ResponseWriter, r *http.Request, _ Device) {
	id := r.PathValue("id")
	if !meeting.ValidBundleID(id) {
		refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed meeting ID"})
		return
	}
	one, lines, err := s.recorder.Show(r.Context(), id)
	if err != nil {
		refuse(w, &Refusal{Status: http.StatusNotFound, Message: s.opts.Name + " does not have that meeting"})
		return
	}
	reply(w, http.StatusOK, meetingText{one, append([]meeting.Line{}, lines...)})
}

// Busy is whether a device's recording is coming in or being made a meeting.
func (s *Server) Busy() bool { return s.recorder.busy() }
