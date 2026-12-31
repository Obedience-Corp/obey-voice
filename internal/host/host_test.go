//go:build !windows

package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// TestMain is also the conversation process: one that answers every line with
// its own ID, and says goodbye on every connection when its host tells it to
// end.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "conversation" {
		os.Exit(standIn(os.Args[2], os.Args[3], os.Args[4]))
	}
	if len(os.Args) > 1 && os.Args[1] == "meeting" {
		os.Exit(standInMeeting(os.Args[2]))
	}
	if len(os.Args) > 1 && os.Args[1] == "listen" {
		os.Exit(standInListener(os.Args[2]))
	}
	os.Exit(m.Run())
}

func standIn(id, socket, session string) int {
	if session == "broken" {
		fmt.Fprintln(os.Stderr, "that model is not installed")
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return 1
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var mu sync.Mutex
	open := map[net.Conn]bool{}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			open[conn] = true
			mu.Unlock()
			go func() {
				lines := bufio.NewReader(conn)
				for {
					line, err := lines.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(line, "big") {
						line = strings.Repeat("x", 3<<20) + "\n"
					}
					_, _ = fmt.Fprintf(conn, "%s:%s", id, line)
				}
			}()
		}
	}()
	_, _ = io.Copy(io.Discard, os.Stdin)
	mu.Lock()
	defer mu.Unlock()
	for conn := range open {
		_, _ = fmt.Fprintln(conn, "saved")
		_ = conn.Close()
	}
	return 0
}

type running struct {
	*Server
	creds   *netapi.Credentials
	address string
	events  chan Event
	blocked atomic.Value
	stop    func()
}

func start(t *testing.T) *running {
	t.Helper()
	return startIn(t, t.TempDir())
}

func startIn(t *testing.T, dir string) *running {
	t.Helper()
	creds, err := netapi.LoadOrCreateCredentials(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &running{creds: creds, events: make(chan Event, 64)}
	r.Server = New(Options{
		Credentials: creds, Name: "desk", Program: "obey-voice",
		Claims: Claims{Dir: filepath.Join(creds.Dir, "open")},
		Command: func(s Spec) *exec.Cmd {
			return exec.Command(os.Args[0], "conversation", s.ID, s.Socket, s.Session)
		},
		Latest: func() string { return "newest" },
		Saved: func(id string) error {
			if id == "missing" {
				return errors.New("no such conversation")
			}
			return nil
		},
		WorkDir: func(dir string) error {
			if dir != "/work" {
				return errors.New("no such folder")
			}
			return nil
		},
		Meetings: standInMeetings(filepath.Join(dir, "recordings")),
		Personas: standInPersonas(),
		Settings: standInSettings(),
		Blocked:  func() string { why, _ := r.blocked.Load().(string); return why },
		On:       func(e Event) { r.events <- e },
	})
	listeners, err := netapi.Listen([]string{"127.0.0.1:0"}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.address = listeners[0].Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Serve(ctx, listeners...); close(done) }()
	r.stop = func() { cancel(); <-done }
	t.Cleanup(r.stop)
	return r
}

func (r *running) code(t *testing.T) string {
	t.Helper()
	pairing, err := r.creds.RefreshPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	code, err := JoinCode(pairing.Code, r.creds.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func client(t *testing.T, known Known) *Client {
	t.Helper()
	c, err := NewClient(known)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (r *running) paired(t *testing.T, name string) (*Client, Known) {
	t.Helper()
	known, err := Pair(t.Context(), r.address, r.code(t), name)
	if err != nil {
		t.Fatal(err)
	}
	client := client(t, known)
	return client, known
}

func (r *running) granted(t *testing.T, name string) (*Client, Known) {
	t.Helper()
	client, known := r.paired(t, name)
	if err := netapi.PermitFull.Set(r.creds.Dir, known.DeviceID, true); err != nil {
		t.Fatal(err)
	}
	return client, known
}

func TestNothingStartsUntilTheModelsCanBeRead(t *testing.T) {
	r := start(t)
	c, _ := r.granted(t, "tablet")
	r.blocked.Store("the computer asks")
	_, err := c.Start(t.Context(), StartRequest{})
	if got := wantRefusal(t, err, http.StatusServiceUnavailable, CodeWaitsForAccess); got.Message != "the computer asks" {
		t.Fatalf("told %q", got.Message)
	}
	if open := r.Conversations(); len(open) != 0 {
		t.Fatalf("open: %v", open)
	}
	for _, path := range []string{"/v1/voices", "/v1/voices/sample?provider=p&voice=v"} {
		wantRefusal(t, call(t.Context(), c.server, c.host, http.MethodGet, path, nil, &struct{}{}), http.StatusServiceUnavailable, CodeWaitsForAccess)
	}
	r.blocked.Store("")
	if _, err := c.Start(t.Context(), StartRequest{}); err != nil {
		t.Fatal(err)
	}
}

func wantRefusal(t *testing.T, err error, status int, code string) Refusal {
	t.Helper()
	refusal, ok := errors.AsType[*Refusal](err)
	if !ok || refusal.Status != status || refusal.Code != code {
		t.Fatalf("got %v (%+v), want %d %s", err, refusal, status, code)
	}
	return *refusal
}

func say(t *testing.T, link net.Conn, line string) string {
	t.Helper()
	if _, err := io.WriteString(link, line+"\n"); err != nil {
		t.Fatal(err)
	}
	answer, err := bufio.NewReader(link).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(answer)
}

func open(t *testing.T, client *Client, want StartRequest) (string, net.Conn) {
	t.Helper()
	id, err := client.Start(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	link, err := client.Link(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return id, link
}

func TestDevicesHaveConversationsOfTheirOwn(t *testing.T) {
	r := start(t)
	laptop, _ := r.granted(t, "laptop")
	tablet, _ := r.granted(t, "tablet")
	mine, one := open(t, laptop, StartRequest{WorkDir: "/work"})
	theirs, two := open(t, tablet, StartRequest{})
	if got := say(t, one, "hello"); got != mine+":hello" {
		t.Errorf("laptop got %q", got)
	}
	if got := say(t, two, "hello"); got != theirs+":hello" || mine == theirs {
		t.Errorf("tablet got %q", got)
	}
	list, err := laptop.Conversations(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("list %+v, %v", list, err)
	}
	if list[0].Device.Name != "laptop" || !list[0].Yours || list[0].Links != 1 || list[1].Device.Name != "tablet" || list[1].Yours {
		t.Errorf("list %+v", list)
	}

	// Another device's conversation and one that never was answer alike.
	_, err = tablet.Link(t.Context(), mine)
	other := wantRefusal(t, err, http.StatusNotFound, CodeNoConversation)
	_, err = tablet.Link(t.Context(), "0123456789ab")
	if none := wantRefusal(t, err, http.StatusNotFound, CodeNoConversation); none != other {
		t.Errorf("another device's: %+v, none: %+v", other, none)
	}
}

func TestLinksToOneConversationAreIndependent(t *testing.T) {
	r := start(t)
	laptop, _ := r.granted(t, "laptop")
	id, one := open(t, laptop, StartRequest{})
	two, err := laptop.Link(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	// Its answer is far more than any buffer on the way, and nobody reads it.
	if _, err := io.WriteString(one, "big\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := say(t, two, "still here"); got != id+":still here" {
		t.Errorf("second link got %q", got)
	}
	line, err := bufio.NewReader(one).ReadString('\n')
	if err != nil || len(line) != len(id)+1+3<<20+1 {
		t.Errorf("a long line came as %d bytes, %v", len(line), err)
	}
	// A dropped link ends nothing.
	_ = one.Close()
	again, err := laptop.Link(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := say(t, again, "back"); got != id+":back" {
		t.Errorf("after a drop got %q", got)
	}
}

func TestUnpairedDevicesAreRefused(t *testing.T) {
	r := start(t)
	_, known := r.granted(t, "laptop")
	for name, token := range map[string]string{
		"no token": "", "made up": "0123456789abcdef", "the host's own token, which names no device": r.creds.Token,
	} {
		t.Run(name, func(t *testing.T) {
			stranger := known
			stranger.Token = token
			client := client(t, stranger)
			_, err := client.Start(t.Context(), StartRequest{})
			wantRefusal(t, err, http.StatusUnauthorized, CodeUnpaired)
			_, err = client.Conversations(t.Context())
			wantRefusal(t, err, http.StatusUnauthorized, CodeUnpaired)
			_, err = client.Link(t.Context(), "0123456789ab")
			wantRefusal(t, err, http.StatusUnauthorized, CodeUnpaired)
		})
	}
	if len(r.running()) != 0 {
		t.Error("a refused device started a conversation")
	}
}

func TestPairedIsNotAllowed(t *testing.T) {
	r := start(t)
	client, known := r.paired(t, "laptop")
	_, err := client.Start(t.Context(), StartRequest{})
	refusal := wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)
	if want := "obey-voice host devices grant " + known.DeviceID; refusal.Command != want {
		t.Errorf("command %q, want %q", refusal.Command, want)
	}
	_, err = client.Conversations(t.Context())
	wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)
	_, err = client.Link(t.Context(), "0123456789ab")
	wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)

	// What serve grants is another thing.
	if err := netapi.PermitSettings.Set(r.creds.Dir, known.DeviceID, true); err != nil {
		t.Fatal(err)
	}
	_, err = client.Start(t.Context(), StartRequest{})
	wantRefusal(t, err, http.StatusForbidden, CodeNotGranted)
}

func TestTakingAccessAwayCutsLinksAndEndsConversations(t *testing.T) {
	for name, take := range map[string]func(dir, id string) error{
		"revoke": func(dir, id string) error { return netapi.PermitFull.Set(dir, id, false) },
		"remove": netapi.RemoveDevice,
	} {
		t.Run(name, func(t *testing.T) {
			r := start(t)
			laptop, known := r.granted(t, "laptop")
			tablet, _ := r.granted(t, "tablet")
			id, link := open(t, laptop, StartRequest{})
			theirs, other := open(t, tablet, StartRequest{})
			if err := take(r.creds.Dir, known.DeviceID); err != nil {
				t.Fatal(err)
			}
			_ = link.SetReadDeadline(time.Now().Add(5 * time.Second))
			if data, err := io.ReadAll(link); errors.Is(err, os.ErrDeadlineExceeded) || len(data) > 0 {
				t.Fatalf("the link carried %q, %v", data, err)
			}
			if _, err := laptop.Link(t.Context(), id); err == nil {
				t.Error("linked again")
			}
			for deadline := time.Now().Add(5 * time.Second); len(r.running()) != 1; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("its conversation is still running")
				}
			}
			if got := say(t, other, "hi"); got != theirs+":hi" {
				t.Errorf("the other device got %q", got)
			}
			// Using the token must not bring a removed device back.
			devices, err := netapi.PairedDevices(r.creds.Dir)
			if want := map[string]int{"revoke": 2, "remove": 1}[name]; err != nil || len(devices) != want {
				t.Errorf("devices %+v, %v", devices, err)
			}
		})
	}
}

func TestStoppingTheHostEndsConversationsFirst(t *testing.T) {
	r := start(t)
	laptop, _ := r.granted(t, "laptop")
	_, link := open(t, laptop, StartRequest{})
	say(t, link, "hello")
	go r.stop()
	data, err := io.ReadAll(link)
	if string(data) != "saved\n" {
		t.Errorf("the link ended with %q, %v", data, err)
	}
	r.stop()
	if n := len(r.running()); n != 0 {
		t.Errorf("%d still running", n)
	}
}

// A computer's address changes. Conversations already open on the old one go on.
func TestSwapMovesTheServer(t *testing.T) {
	r := start(t)
	c, known := r.granted(t, "laptop")
	id, link := open(t, c, StartRequest{})
	next, err := netapi.Listen([]string{"127.0.0.1:0"}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	var old net.Listener
	for listener := range r.listeners {
		old = listener
	}
	r.mu.Unlock()
	r.Swap(old, next[0])
	if got := say(t, link, "hello"); got != id+":hello" {
		t.Errorf("on the old address: %q", got)
	}
	if conn, err := net.Dial("tcp", r.address); err == nil {
		_ = conn.Close()
		t.Error("the old address still answers")
	}
	known.Address = next[0].Addr().String()
	if running, err := client(t, known).Conversations(t.Context()); err != nil || len(running) != 1 {
		t.Errorf("on the new address: %+v, %v", running, err)
	}
}

func TestRefuseIfIdle(t *testing.T) {
	r := start(t)
	c, _ := r.granted(t, "laptop")
	open(t, c, StartRequest{})
	if r.RefuseIfIdle() {
		t.Fatal("idle with a conversation open")
	}
	idle := start(t)
	c, _ = idle.granted(t, "laptop")
	if !idle.RefuseIfIdle() {
		t.Fatal("not idle with none open")
	}
	_, err := c.Start(t.Context(), StartRequest{})
	wantRefusal(t, err, http.StatusServiceUnavailable, "")
}

func TestStartRequests(t *testing.T) {
	r := start(t)
	laptop, _ := r.granted(t, "laptop")
	for name, want := range map[string]StartRequest{
		"both":          {Resume: "a", Continue: true},
		"saved folder":  {Resume: "a", WorkDir: "/work"},
		"saved persona": {Continue: true, Persona: "ada"},
		"missing":       {Resume: "missing"},
		"bad folder":    {WorkDir: "/nowhere"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := laptop.Start(t.Context(), want)
			wantRefusal(t, err, http.StatusBadRequest, "")
		})
	}
	_, err := laptop.Start(t.Context(), StartRequest{Resume: "broken"})
	if refusal := wantRefusal(t, err, http.StatusInternalServerError, ""); !strings.Contains(refusal.Message, "that model is not installed") {
		t.Errorf("a conversation that cannot start says %q", refusal.Message)
	}
}

func TestOpenElsewhere(t *testing.T) {
	r := start(t)
	laptop, known := r.granted(t, "laptop")
	tablet, _ := r.granted(t, "tablet")
	id, _ := open(t, laptop, StartRequest{Continue: true})
	claim, err := r.opts.Claims.Take("newest", Holder{Conversation: id, Device: Device{ID: known.DeviceID, Name: "laptop"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tablet.Start(t.Context(), StartRequest{Resume: "newest"})
	if refusal := wantRefusal(t, err, http.StatusConflict, CodeOpenElsewhere); !strings.Contains(refusal.Message, "laptop") {
		t.Errorf("refusal %q does not name the device", refusal.Message)
	}
	_, err = tablet.Start(t.Context(), StartRequest{Continue: true})
	wantRefusal(t, err, http.StatusConflict, CodeOpenElsewhere)
	if again, err := laptop.Start(t.Context(), StartRequest{Resume: "newest"}); err != nil || again != id {
		t.Errorf("the device that has it got %q, %v, want %q", again, err, id)
	}
	claim.Release()
	if _, err := tablet.Start(t.Context(), StartRequest{Resume: "newest"}); err != nil {
		t.Errorf("after it was let go: %v", err)
	}
}

func TestPairingCodes(t *testing.T) {
	r := start(t)
	good := r.code(t)
	digits, rest, _ := strings.Cut(good, "-")
	wrong := "000000"
	if digits == wrong {
		wrong = "000001"
	}
	_, err := Pair(t.Context(), r.address, wrong+"-"+rest, "laptop")
	wantRefusal(t, err, http.StatusUnauthorized, CodeBadCode)
	if _, err := Pair(t.Context(), r.address, strings.ToLower(good), "laptop"); err != nil {
		t.Fatalf("the right code, in small letters: %v", err)
	}
	_, err = Pair(t.Context(), r.address, good, "laptop")
	wantRefusal(t, err, http.StatusUnauthorized, CodeBadCode)

	good = r.code(t)
	_, err = Pair(t.Context(), r.address, good, "\x1b[2J \n")
	if err != nil {
		t.Fatalf("a name with control characters: %v", err)
	}
	_, err = Pair(t.Context(), r.address, r.code(t), " \n")
	wantRefusal(t, err, http.StatusBadRequest, "")
	for _, code := range []string{"", "482913", digits + "-" + rest[:14], "48291x-" + rest, digits + "-" + strings.Repeat("1", 16)} {
		if _, err := Pair(t.Context(), r.address, code, "laptop"); !errors.Is(err, ErrCodeForm) {
			t.Errorf("code %q: %v", code, err)
		}
	}
	devices, err := netapi.PairedDevices(r.creds.Dir)
	if err != nil || len(devices) != 2 {
		t.Fatalf("devices %+v, %v", devices, err)
	}
	for _, d := range devices {
		if strings.ContainsRune(d.DeviceName, '\x1b') || d.Full {
			t.Errorf("device %+v", d)
		}
	}
}

func TestPairingAttemptsAreLimited(t *testing.T) {
	r := start(t)
	_, rest, _ := strings.Cut(r.code(t), "-")
	for range 10 {
		_, _ = Pair(t.Context(), r.address, "000000-"+rest, "laptop")
	}
	_, err := Pair(t.Context(), r.address, r.code(t), "laptop")
	wantRefusal(t, err, http.StatusTooManyRequests, "")
}

// TestAnotherComputerIsToldNothing puts a server with another certificate
// where the host was, and records every byte of what it is sent once the
// handshake is done.
func TestAnotherComputerIsToldNothing(t *testing.T) {
	r := start(t)
	_, known := r.granted(t, "laptop")
	other, err := netapi.LoadOrCreateCredentials(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var mu sync.Mutex
	var heard bytes.Buffer
	accepted := 0
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted++
			mu.Unlock()
			go func() {
				defer raw.Close()
				conn := tls.Server(raw, other.TLSConfig())
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				data, _ := io.ReadAll(conn)
				mu.Lock()
				heard.Write(data)
				mu.Unlock()
			}()
		}
	}()
	known.Address = listener.Addr().String()
	client := client(t, known)
	if _, err := Pair(t.Context(), known.Address, r.code(t), "laptop"); !errors.Is(err, ErrOtherComputer) {
		t.Errorf("pair: %v", err)
	}
	if _, err := client.Start(t.Context(), StartRequest{}); !errors.Is(err, ErrOtherComputer) {
		t.Errorf("start: %v", err)
	}
	if _, err := client.Link(t.Context(), "0123456789ab"); !errors.Is(err, ErrOtherComputer) {
		t.Errorf("link: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if accepted != 3 || heard.Len() > 0 {
		t.Errorf("%d connections, and it was sent %q", accepted, heard.String())
	}
}

func TestAWebPageCannotLink(t *testing.T) {
	r := start(t)
	laptop, known := r.granted(t, "laptop")
	id, _ := open(t, laptop, StartRequest{})
	_, response, err := websocket.Dial(t.Context(), "wss://"+r.address+"/v1/conversations/"+id+"/link", &websocket.DialOptions{
		HTTPClient: laptop.server,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + known.Token}, "Origin": {"https://example.com"}},
	})
	if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Errorf("a page from another site got %v, %v", response, err)
	}
}

func TestClaims(t *testing.T) {
	claims := Claims{Dir: filepath.Join(t.TempDir(), "open")}
	by := Holder{Conversation: "one", Device: Device{ID: "1", Name: "laptop"}}
	claim, err := claims.Take("saved", by)
	if err != nil {
		t.Fatal(err)
	}
	_, err = claims.Take("saved", Holder{Conversation: "two"})
	if held, ok := errors.AsType[*HeldError](err); !ok || held.Holder != by {
		t.Errorf("a second claim: %v", err)
	}
	if holder, held := claims.Holder("saved"); !held || holder != by {
		t.Errorf("holder %+v, %v", holder, held)
	}
	claim.Release()
	claim.Release()
	if _, held := claims.Holder("saved"); held {
		t.Error("held after it was let go")
	}
	// Many at once: only ever one has it.
	var wg sync.WaitGroup
	var mu sync.Mutex
	having := 0
	for range 8 {
		wg.Go(func() {
			for range 50 {
				claim, err := claims.Take("saved", by)
				if err != nil {
					continue
				}
				mu.Lock()
				if having++; having > 1 {
					t.Error("two have it")
				}
				mu.Unlock()
				mu.Lock()
				having--
				mu.Unlock()
				claim.Release()
			}
		})
	}
	wg.Wait()
	if _, err := claims.Take("", by); err == nil {
		t.Error("claimed nothing")
	}
	outside, err := claims.Take("../../x", by)
	if err != nil {
		t.Fatal(err)
	}
	defer outside.Release()
	if files, _ := filepath.Glob(filepath.Join(claims.Dir, "*.open")); len(files) != 1 {
		t.Errorf("a claim is kept outside its directory: %q", files)
	}
}

func TestKnownHosts(t *testing.T) {
	known := KnownHosts{Dir: filepath.Join(t.TempDir(), "connect")}
	creds, err := netapi.LoadOrCreateCredentials(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := os.ReadFile(filepath.Join(creds.Dir, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	desk := Known{Name: "desk", Address: "192.0.2.7:7263", Certificate: string(cert), Token: "secret", DeviceID: "1"}
	if err := known.Save(desk); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"desk", "DESK", "192.0.2.7", "192.0.2.7:7263"} {
		if got, err := known.Find(who); err != nil || got != desk {
			t.Errorf("find %q: %+v, %v", who, got, err)
		}
	}
	if _, err := known.Find("attic"); !errors.Is(err, ErrUnknownHost) {
		t.Errorf("an unknown host: %v", err)
	}
	files, _ := os.ReadDir(known.Dir)
	info, err := files[0].Info()
	if err != nil || len(files) != 1 || info.Mode().Perm() != 0o600 {
		t.Errorf("files %v, mode %v, %v", files, info.Mode(), err)
	}
	moved, err := known.Move(desk, "192.0.2.8:7263")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := known.Find("desk"); err != nil || got != moved {
		t.Errorf("after moving: %+v, %v", got, err)
	}
	// Two of the same name have to be told apart.
	if err := known.Save(desk); err != nil {
		t.Fatal(err)
	}
	if _, err := known.Find("desk"); err == nil || errors.Is(err, ErrUnknownHost) {
		t.Errorf("two called desk: %v", err)
	}
}

func TestRefusalIsJSON(t *testing.T) {
	data, err := json.Marshal(&Refusal{Status: 403, Code: CodeNotGranted, Message: "no", Command: "run this"})
	if want := `{"code":"not_granted","error":"no","command":"run this"}`; err != nil || string(data) != want {
		t.Errorf("%s, %v", data, err)
	}
}

// The address is not part of who the host is, and neither is what its
// certificate happens to name.
func TestACertificateIsTrustedWhereverItIs(t *testing.T) {
	for name, names := range map[string]x509.Certificate{
		"only an address": {IPAddresses: []net.IP{net.ParseIP("192.0.2.7")}},
		"only an IPv6":    {IPAddresses: []net.IP{net.ParseIP("2001:db8::7")}},
		"another name":    {DNSNames: []string{"not a name", "desk.example"}},
	} {
		t.Run(name, func(t *testing.T) {
			cert, known := certified(t, names, time.Now().Add(time.Hour))
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/pair" {
					reply(w, http.StatusOK, paired{Token: "token", Host: "desk", Device: Device{ID: "1", Name: "laptop"}})
					return
				}
				reply(w, http.StatusOK, conversationList{})
			}))
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			server.StartTLS()
			defer server.Close()
			address := server.Listener.Addr().String()
			code, err := JoinCode("123456", known.Fingerprint())
			if err != nil {
				t.Fatal(err)
			}
			got, err := Pair(t.Context(), address, code, "laptop")
			if err != nil || got.Fingerprint() != known.Fingerprint() {
				t.Fatalf("paired with %+v, %v", got, err)
			}
			_, port, _ := net.SplitHostPort(address)
			got.Address = net.JoinHostPort("localhost", port)
			if _, err := client(t, got).Conversations(t.Context()); err != nil {
				t.Errorf("at another address: %v", err)
			}
		})
	}
}

func TestACertificateOutOfItsTimeIsNotAnotherComputer(t *testing.T) {
	cert, known := certified(t, x509.Certificate{DNSNames: []string{"localhost"}}, time.Now().Add(-time.Minute))
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	known.Address = server.Listener.Addr().String()
	_, err := client(t, known).Conversations(t.Context())
	if err == nil || errors.Is(err, ErrOtherComputer) || !strings.Contains(err.Error(), "clock") {
		t.Errorf("got %v", err)
	}
}

func certified(t *testing.T, template x509.Certificate, until time.Time) (tls.Certificate, Known) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template.SerialNumber = big.NewInt(1)
	template.NotBefore, template.NotAfter = until.Add(-2*time.Hour), until
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		Known{Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), Token: "token"}
}
