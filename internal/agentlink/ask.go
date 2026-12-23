package agentlink

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// What a client that draws its own screens needs of the computer the agent
// runs on, and cannot read there itself. Each is one request and one answer.
const (
	MethodPicture  = "picture"  // Text: a picture's ID and format, "<id>.png"
	MethodPersonas = "personas" // the personas the conversation can switch to
)

const (
	EventPicture  = "picture"  // Picture
	EventPersonas = "personas" // []Persona
)

// Picture is one shown in the conversation. Its ID is the SHA-256 of Data.
type Picture struct {
	ID   string `json:"id"`
	Data []byte `json:"data,omitempty"`
	// Error is why there is no Data.
	Error string `json:"error,omitempty"`
}

// Persona is one of the agent's computer, by the names the desktop app's own
// list has. Active is the one a new conversation there starts with.
type Persona struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Provider    string `json:"provider,omitempty"`
	Voice       string `json:"voice,omitempty"`
	Active      bool   `json:"active"`
}

func picture(name string) Picture {
	id, format, _ := strings.Cut(name, ".")
	data, err := chatmedia.DefaultStore().Read(chatmedia.Ref{ID: id, Name: id, Format: format})
	if err != nil {
		return Picture{ID: id, Error: "The picture could not be read on that computer"}
	}
	return Picture{ID: id, Data: data}
}

func personas() ([]Persona, error) {
	cfg, err := config.LoadRaw()
	if err != nil {
		return nil, err
	}
	profiles, err := persona.List()
	if err != nil {
		return nil, err
	}
	active, all := persona.ActiveID(cfg), []Persona{}
	for _, p := range profiles {
		if !p.Inactive {
			all = append(all, Persona{ID: p.ID, DisplayName: p.DisplayName, Provider: p.TTS.Provider, Voice: p.TTS.Voice, Active: p.ID == active})
		}
	}
	return all, nil
}

// Personas asks for them. It reads until the answer, so it is for a
// connection of its own.
func (c *Conn) Personas() ([]Persona, error) {
	var all []Persona
	return all, c.ask(Request{Method: MethodPersonas}, EventPersonas, &all)
}

// Picture asks for one, on a connection of its own as Personas does.
func (c *Conn) Picture(id, format string) ([]byte, error) {
	var p Picture
	if err := c.ask(Request{Method: MethodPicture, Text: id + "." + format}, EventPicture, &p); err != nil {
		return nil, err
	}
	if p.Error != "" {
		return nil, errors.New(p.Error)
	}
	return p.Data, nil
}

// ErrCutOff is a connection that ended before an answer.
var ErrCutOff = errors.New("agentlink: the connection ended before the answer")

func (c *Conn) ask(r Request, answer string, into any) error {
	if c.Send(r) != nil {
		return ErrCutOff
	}
	for {
		e, ok := c.Next()
		switch {
		case !ok:
			return ErrCutOff
		case e.Event == answer:
			return json.Unmarshal(e.Data, into)
		case e.Event == EventError:
			var why string
			_ = json.Unmarshal(e.Data, &why)
			return errors.New(why)
		}
	}
}
