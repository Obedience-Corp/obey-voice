package discovery

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/ollamamem"
)

func TestChatModelsLeavesOutWhatCannotConverse(t *testing.T) {
	t.Setenv(ollamamem.FreeMemoryEnv, "10000000000")
	can := map[string]string{
		"embed:latest": `["embedding"]`, "speech:latest": `["audio"]`, "plain:latest": `["completion"]`,
		"small:latest": `["completion","tools"]`, "big:70b": `["completion","tools"]`, "far:cloud": `["completion","tools"]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			fmt.Fprint(w, `{"models":[{"name":"embed:latest","size":1},{"name":"far:cloud","size":300,"remote_host":"https://ollama.com"},
				{"name":"small:latest","size":4000000000},{"name":"speech:latest","size":2},{"name":"plain:latest","size":3},{"name":"big:70b","size":9000000000}]}`)
			return
		}
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		fmt.Fprintf(w, `{"capabilities":%s}`, can[req.Model])
	}))
	defer srv.Close()
	got, err := ChatModels(t.Context(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	want := []ChatModel{
		{Name: "big:70b", Size: 9e9, Fit: FitNo},
		{Name: "small", Size: 4e9, Fit: FitYes},
		{Name: "far:cloud", Size: 300, Hosted: true},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
