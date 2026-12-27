package host

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
)

// SettingsList is this computer's settings. The model, the voice and the
// model of the workers are each several settings that only make sense
// together, so they are also given, and changed, as one.
type SettingsList struct {
	Settings []Setting   `json:"settings"`
	Brain    BrainChoice `json:"brain"`
	Voice    VoiceChoice `json:"voice"`
	// Worker is empty where workers use the model of the conversation.
	Worker BrainChoice `json:"worker"`
	// Tiers: workers are set up by how hard a job is, on the computer, and
	// Worker is not used.
	Tiers bool `json:"tiers,omitzero"`
}

// Setting is one of them, with what a device needs to show it.
type Setting struct {
	Key string `json:"key"`
	// Type is "bool", "int", "float", "string", "enum" or "list<string>".
	Type    string          `json:"type"`
	Group   string          `json:"group"`
	Title   string          `json:"title"`
	Help    string          `json:"help"`
	Unit    string          `json:"unit,omitempty"`
	Min     *float64        `json:"min,omitempty"`
	Max     *float64        `json:"max,omitempty"`
	Options []SettingOption `json:"options,omitempty"`
	Default any             `json:"default"`
	Value   any             `json:"value"`
	// Fixed: a variable of the host's environment decides it, and a change
	// would do nothing.
	Fixed bool `json:"fixed,omitzero"`
	// Personas can have their own.
	Personas bool `json:"personas,omitzero"`
}

// SettingOption is one value an "enum" can have. Note says why it would not
// work now.
type SettingOption struct {
	Value string `json:"value"`
	Title string `json:"title,omitempty"`
	Note  string `json:"note,omitempty"`
}

// SettingsChange is what a device changes, all of it or nothing. A null in Set
// puts that setting back to its default.
type SettingsChange struct {
	Set    map[string]any `json:"set,omitempty"`
	Brain  *BrainChoice   `json:"brain,omitempty"`
	Voice  *VoiceChoice   `json:"voice,omitempty"`
	Worker *BrainChoice   `json:"worker,omitempty"`
}

// Settings is what a host does with its own.
type Settings struct {
	List   func() (SettingsList, error)
	Change func(SettingsChange) error
}

const settingsBody = 256 << 10

func (s *Server) settings(mux *http.ServeMux) {
	do := s.opts.Settings
	if do == nil {
		return
	}
	var one sync.Mutex
	list := func(w http.ResponseWriter, err error) {
		var all SettingsList
		if err == nil {
			all, err = do.List()
		}
		if refusal, ok := errors.AsType[*Refusal](err); ok {
			refuse(w, refusal)
		} else if err != nil {
			refuse(w, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()})
		} else {
			reply(w, http.StatusOK, all)
		}
	}
	mux.HandleFunc("GET /v1/settings", s.allowed(func(w http.ResponseWriter, _ *http.Request, _ Device) {
		one.Lock()
		defer one.Unlock()
		list(w, nil)
	}))
	mux.HandleFunc("PATCH /v1/settings", s.allowed(func(w http.ResponseWriter, r *http.Request, _ Device) {
		var body SettingsChange
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsBody)).Decode(&body); err != nil {
			refuse(w, &Refusal{Status: http.StatusBadRequest, Message: "malformed request"})
			return
		}
		one.Lock()
		defer one.Unlock()
		list(w, do.Change(body))
	}))
}
