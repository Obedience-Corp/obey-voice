//go:build !windows

package host

import (
	"net/http"
	"testing"
)

func standInSettings() *Settings {
	now := SettingsList{Settings: []Setting{{Key: "timers", Type: "bool", Value: true}}}
	return &Settings{
		List: func() (SettingsList, error) { return now, nil },
		Change: func(c SettingsChange) error {
			on, ok := c.Set["timers"].(bool)
			if !ok {
				return &Refusal{Status: http.StatusBadRequest, Message: "no such setting"}
			}
			now.Settings = []Setting{{Key: "timers", Type: "bool", Value: on}}
			return nil
		},
	}
}

func TestSettingsAreReadAndChanged(t *testing.T) {
	r := start(t)
	tablet, _ := r.granted(t, "tablet")
	ask := func(method string, body any) (SettingsList, error) {
		var all SettingsList
		return all, call(t.Context(), tablet.server, tablet.host, method, "/v1/settings", body, &all)
	}
	if all, err := ask(http.MethodGet, nil); err != nil || len(all.Settings) != 1 || all.Settings[0].Value != true {
		t.Fatalf("%+v, %v", all, err)
	}
	if all, err := ask(http.MethodPatch, SettingsChange{Set: map[string]any{"timers": false}}); err != nil || all.Settings[0].Value != false {
		t.Fatalf("%+v, %v", all, err)
	}
	_, err := ask(http.MethodPatch, SettingsChange{Set: map[string]any{"other": 1}})
	wantRefusal(t, err, http.StatusBadRequest, "")
	_, err = ask(http.MethodPatch, "timers")
	wantRefusal(t, err, http.StatusBadRequest, "")

	stranger, _ := r.paired(t, "stranger")
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		err := call(t.Context(), stranger.server, stranger.host, method, "/v1/settings", nil, &struct{}{})
		wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)
	}
}
