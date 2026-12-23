package hostctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// Process is the host's own process, as the programs that control it see it.
type Process struct {
	Credentials *netapi.Credentials
	Name        string
	Command     string // as New's
	Program     string // the file this process runs, by a name that outlives an update
	Version     string
	Background  bool
	// Conversations are the ones open.
	Conversations func() []host.Conversation
	// Stop ends the host. It must return promptly.
	Stop func()

	since time.Time
	file  os.FileInfo

	mu        sync.Mutex
	address   string
	localOnly bool
	updated   bool
	problem   string
	code      *madeCode
	changed   chan struct{}
	release   func()
	server    *http.Server
}

type madeCode struct {
	code    string
	expires time.Time
}

type (
	processStatus struct {
		Status
		Running []host.Conversation `json:"running"`
		Keys    []string            `json:"keys"` // names, never values
	}
	codeRequest struct {
		Fresh bool `json:"fresh"`
	}
	stopped struct {
		Conversations int `json:"conversations"`
	}
)

// ErrRunning is a config directory that has a host already.
var ErrRunning = errors.New("this computer already lets other devices connect: another copy of the program is doing it")

func socketPath(dir string) string {
	return localsocket.Fit(filepath.Join(dir, "control.sock"), "obey-voice-host", shortHash(dir)+".sock")
}

// Claim makes this the one host of its directory, until Close. ErrRunning when
// there is another.
func (p *Process) Claim() error {
	dir := p.Credentials.Dir
	if err := privateDir(dir); err != nil {
		return err
	}
	release, err := host.Lock(filepath.Join(dir, "running.lock"))
	if errors.Is(err, host.ErrLocked) {
		return ErrRunning
	}
	if err != nil {
		return err
	}
	p.release, p.since, p.changed = release, time.Now(), make(chan struct{}, 1)
	p.file, _ = os.Stat(p.Program)
	return nil
}

// Serve answers the user's own programs on this computer, until Close.
func (p *Process) Serve(ctx context.Context) error {
	listener, err := localsocket.Listen(ctx, socketPath(p.Credentials.Dir))
	if err != nil {
		return fmt.Errorf("answer the programs on this computer: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { answer(w, p.status(), nil) })
	mux.HandleFunc("POST /code", func(w http.ResponseWriter, r *http.Request) {
		var want codeRequest
		if err := json.NewDecoder(r.Body).Decode(&want); err != nil {
			answer(w, nil, err)
			return
		}
		code, err := p.Code(want.Fresh)
		answer(w, code, err)
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, stopped{len(p.Conversations())}, nil)
		p.Stop()
	})
	p.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = p.server.Serve(listener) }()
	return clearFailure(p.Credentials.Dir)
}

// Close lets another host be started. Call it once everything has been saved:
// until then the programs waiting for the host to end are told that it is
// still there.
func (p *Process) Close() {
	if p.server != nil {
		_ = p.server.Close()
	}
	if p.release != nil {
		p.release()
	}
}

// Failed leaves why the host did not start for whoever turned it on.
func Failed(dir string, why error) error {
	f := failure{Message: why.Error()}
	f.Port, _ = errors.AsType[*PortError](why)
	return writeJSON(dir, failureName, f)
}

// SetAddress is what devices are to connect to from now on.
func (p *Process) SetAddress(address string, localOnly bool) {
	p.mu.Lock()
	p.address, p.localOnly = address, localOnly
	p.mu.Unlock()
	p.tell()
}

func (p *Process) status() processStatus {
	running := p.Conversations()
	p.mu.Lock()
	defer p.mu.Unlock()
	s := processStatus{Running: running, Keys: apiKeys(), Status: Status{
		Background: p.Background, Name: p.Name, Address: p.address, LocalOnly: p.localOnly,
		Since: p.since, Version: p.Version, Updated: p.updated, Problem: p.problem,
	}}
	if p.code != nil {
		if code, err := p.printed(); err == nil {
			s.Code = &code
		}
	}
	return s
}

// printed is the code there is, as a person copies it. It is made each time,
// because the address can have changed.
func (p *Process) printed() (Code, error) {
	joined, err := host.JoinCode(p.code.code, p.Credentials.Fingerprint)
	if err != nil {
		return Code{}, err
	}
	return Code{
		Code: joined, Address: p.address, Expires: p.code.expires,
		Command: p.Command + " connect " + p.address + " --code " + joined,
	}, nil
}

// Code is Host.Code, in the host itself.
func (p *Process) Code(fresh bool) (Code, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fresh || p.code == nil || !time.Now().Before(p.code.expires) {
		made, err := p.Credentials.RefreshPairingCode()
		if err != nil {
			return Code{}, err
		}
		p.code = &madeCode{made.Code, made.ExpiresAt}
		p.tell()
	}
	return p.printed()
}

// Used is the code having added a device: it does not work again.
func (p *Process) Used() {
	p.mu.Lock()
	p.code = nil
	p.mu.Unlock()
	p.tell()
}

// Changed receives when there may be another code or address to show.
func (p *Process) Changed() <-chan struct{} { return p.changed }

func (p *Process) tell() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// checkEvery is how often the program's file is looked at.
const checkEvery = 3 * time.Second

// Watch notices that the program has been replaced, as an update does, and
// calls restart each time it looks from then on, until ctx ends. restart is
// not called while a code is waiting to be used.
func (p *Process) Watch(ctx context.Context, restart func()) {
	var seen os.FileInfo
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(checkEvery):
		}
		now, err := os.Stat(p.Program)
		if err != nil || p.file == nil || unchanged(p.file, now) {
			// Gone is an update that is under way, or a program removed.
			seen = nil
			continue
		}
		if seen == nil || !unchanged(seen, now) {
			// It may still be being written.
			seen = now
			continue
		}
		p.mu.Lock()
		p.updated = true
		waiting := p.code != nil && time.Now().Before(p.code.expires)
		p.mu.Unlock()
		if !waiting {
			restart()
		}
	}
}

func unchanged(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type refusal struct {
	Error string `json:"error"`
}

func answer(w http.ResponseWriter, body any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		body = refusal{err.Error()}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// ask is one request to the host. localsocket.ErrNobody when there is none.
func (h *Host) ask(ctx context.Context, method, path string, body, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return localsocket.Dial(ctx, socketPath(h.dir))
		},
	}}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://host"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	response, err := client.Do(r)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, os.ErrPermission) {
			// It can go between accepting and answering, too.
			return localsocket.ErrNobody
		}
		return fmt.Errorf("ask the host: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var why refusal
		_ = json.NewDecoder(response.Body).Decode(&why)
		return fmt.Errorf("the host answered %s: %s", response.Status, why.Error)
	}
	return json.NewDecoder(response.Body).Decode(into)
}
