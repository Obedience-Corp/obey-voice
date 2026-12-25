package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

// A chat can run on one computer with its window on another. What acts on the
// desktop then has to act where the person is: the chat sends what it copies
// to the window, and the window reads its own clipboard and its own files.

// Elsewhere is the other computer, for an Agent whose window is on one. Such
// an agent is one person's conversation rather than an assistant that is
// always there: leaving ends it, as quitting the terminal app does, and only
// losing the window does not.
type Elsewhere struct {
	// Copy puts something on the window's clipboard, and Bell rings its
	// terminal. The same rules as Agent.State.
	Copy func(Copied)
	Bell func()
	// TypingOnly is a conversation with no microphone and no speaker. The
	// screen says that once, in place of what each of them is doing.
	TypingOnly bool
	// Silent says whether no window is lending the conversation its
	// microphone and speaker now. Nil when TypingOnly.
	Silent func() bool
	// Record has the person's device record a meeting they asked for. False
	// when it cannot now.
	Record func(title string) bool
}

// Recorded is how far a meeting is that the person's device recorded because
// they asked for it in this conversation: over, with no Seconds when nothing
// was recorded, and with Meeting, its ID on this computer, once the transcript
// is there.
type Recorded struct {
	Title   string `json:"title,omitempty"`
	Seconds int64  `json:"seconds,omitempty"`
	Meeting string `json:"meeting,omitempty"`
}

// Copied is what goes on a clipboard: text, or a picture in Format.
type Copied struct {
	Text   string `json:"text,omitempty"`
	Image  []byte `json:"image,omitempty"`
	Format string `json:"format,omitempty"`
}

var errOpensThere = errors.New("this would open on the computer the conversation runs on, not on yours")

// apply points the app at the window's desktop instead of this one.
func (e *Elsewhere) apply(a App) App {
	a = a.withClipboard(elsewhereClipboard{e})
	a.conversation.typingOnly = e.TypingOnly
	a.conversation.soundAway = e.Silent
	a.conversation.bell = writerFunc(func([]byte) { e.Bell() })
	a.conversation.openPicture = func(context.Context, string) error {
		return fmt.Errorf("%w. Copy the picture instead", errOpensThere)
	}
	a.conversation.openRecording = func(context.Context, string) error { return errOpensThere }
	return a
}

type elsewhereClipboard struct{ to *Elsewhere }

func (c elsewhereClipboard) ReadAll() (string, error) {
	return "", errors.New("use your terminal's own paste")
}

func (c elsewhereClipboard) WriteAll(text string) error {
	c.to.Copy(Copied{Text: text})
	return nil
}

func (c elsewhereClipboard) WriteImage(_ context.Context, path, format string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the picture: %w", err)
	}
	c.to.Copy(Copied{Image: data, Format: format})
	return nil
}

// PutOnClipboard puts what a chat elsewhere copied on this computer's
// clipboard.
func PutOnClipboard(what Copied) error {
	if len(what.Image) == 0 {
		return systemClipboardWrite(what.Text)
	}
	f, err := os.CreateTemp("", "obey-copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(what.Image)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
	defer cancel()
	return systemClipboardWriteImage(ctx, f.Name(), what.Format)
}

// DeviceClipboard is what is on this computer's clipboard: a picture if there
// is one, and otherwise text.
func DeviceClipboard() (text string, picture []byte, err error) {
	if picture, err = (systemClipboard{}).ReadImage(); err != nil || len(picture) > 0 {
		return "", picture, err
	}
	text, err = systemClipboardRead()
	return text, nil, err
}

// LocalPictures reads the pictures on this computer that pasted text names,
// which is what dropping files on a terminal pastes. None when the text is
// anything else, or names files that are not here.
func LocalPictures(text string) ([][]byte, error) {
	paths, ok := chatmedia.Paths(text)
	if !ok {
		return nil, nil
	}
	for _, path := range paths {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil, nil
		}
	}
	return PictureFiles(paths)
}

// PictureFiles reads pictures on this computer, to send them to another.
func PictureFiles(paths []string) ([][]byte, error) {
	var pictures [][]byte
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a file", filepath.Base(path))
		}
		if info.Size() > chatmedia.MaxSourceBytes {
			return nil, fmt.Errorf("the picture is over %d MiB", chatmedia.MaxSourceBytes>>20)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		pictures = append(pictures, data)
	}
	return pictures, nil
}
