//go:build !integration && !windows

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A conversation process holds what it has open for exactly as long as it is
// open, through a change of session.
func TestConversationsClaimTheirSessions(t *testing.T) {
	claims := host.Claims{Dir: filepath.Join(t.TempDir(), "open")}
	var fail error
	build := func(_ context.Context, _ appTUI.BuildProgress, sessionID, _ string) (*appTUI.ConversationRuntime, error) {
		if fail != nil {
			return nil, fail
		}
		if sessionID == "" {
			sessionID = "new"
		}
		return &appTUI.ConversationRuntime{SessionID: sessionID, Cleanup: func() {}}, nil
	}
	laptop := claiming(claims, host.Holder{Conversation: "1", Device: host.Device{Name: "laptop"}}, "saved", build)
	tablet := claiming(claims, host.Holder{Conversation: "2", Device: host.Device{Name: "tablet"}}, "", build)

	first, err := laptop(t.Context(), nil, "", "")
	if err != nil || first.SessionID != "saved" {
		t.Fatalf("the session it was started for: %+v, %v", first, err)
	}
	_, err = tablet(t.Context(), nil, "saved", "")
	if open, ok := errors.AsType[*appTUI.SessionOpenError](err); !ok || open.Where != "laptop" {
		t.Errorf("open on the laptop: %v", err)
	}
	first.Cleanup()
	fail = errors.New("no model")
	if _, err := tablet(t.Context(), nil, "saved", ""); !errors.Is(err, fail) {
		t.Errorf("a build that fails: %v", err)
	}
	fail = nil
	second, err := laptop(t.Context(), nil, "", "")
	if err != nil || second.SessionID != "new" {
		t.Fatalf("a new one after it: %+v, %v", second, err)
	}
	if holder, held := claims.Holder("new"); !held || holder.Conversation != "1" {
		t.Errorf("a new conversation is held by %+v, %v", holder, held)
	}
	if _, held := claims.Holder("saved"); held {
		t.Error("the first is still held, after it was closed or by a build that failed")
	}
	second.Cleanup()
}

func TestHostDevicesCommands(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	creds, err := netapi.LoadOrCreateCredentials(hostDir())
	if err != nil {
		t.Fatal(err)
	}
	code, err := creds.RefreshPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := creds.ExchangePairingCodeForDevice(code.Code, "tablet")
	if err != nil {
		t.Fatal(err)
	}
	devices := func(args ...string) (string, error) {
		cmd := newHostDevicesCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	for _, step := range []struct {
		args []string
		want string
	}{
		{nil, id + "  not allowed  tablet"},
		{[]string{"grant", id}, "tablet is allowed."},
		{[]string{"list"}, id + "  allowed      tablet"},
		{[]string{"revoke", id}, "tablet is no longer allowed."},
		{[]string{"list"}, "not allowed"},
		{[]string{"remove", id}, "tablet is removed."},
		{[]string{"list"}, "No paired devices"},
	} {
		if got, err := devices(step.args...); err != nil || !strings.Contains(got, step.want) {
			t.Errorf("devices %v: %q, %v, want %q", step.args, got, err, step.want)
		}
	}
	for _, args := range [][]string{{"grant", id}, {"remove", id}, {"grant", "../../token"}} {
		if out, err := devices(args...); err == nil {
			t.Errorf("devices %v: %q", args, out)
		}
	}
}

// What a window is told when it cannot go on has to stop it from trying, and
// a host that is only busy or restarting must not.
func TestExplainStopsOnlyWhatIsFinal(t *testing.T) {
	desk := host.Known{Name: "desk"}
	command := "obey-voice host devices grant 0123456789abcdef"
	for _, test := range []struct {
		err   error
		final bool
		says  string
	}{
		{&host.Refusal{Status: http.StatusForbidden, Code: host.CodeNotGranted, Message: "no", Command: command}, true, "`" + command + "`"},
		{&host.Refusal{Status: http.StatusUnauthorized, Code: host.CodeUnpaired, Message: "no"}, true, "obey-voice host"},
		{&host.Refusal{Status: http.StatusNotFound, Code: host.CodeNoConversation, Message: "no"}, true, "--continue"},
		{&host.Refusal{Status: http.StatusConflict, Code: host.CodeOpenElsewhere, Message: "it is open on tablet"}, true, "open on tablet"},
		{&agentlink.MismatchError{Name: "Obey Voice"}, true, "desk"},
		{&host.Refusal{Status: http.StatusTooManyRequests, Message: "slow down"}, false, "slow down"},
		{&host.Refusal{Status: http.StatusServiceUnavailable, Message: "stopping"}, false, "stopping"},
		{host.ErrOtherComputer, false, "nothing was sent"},
		{errors.New("no route to host"), false, "no route"},
	} {
		got := explain(test.err, desk, "obey-voice")
		if (got != test.err) != test.final || !strings.Contains(got.Error(), test.says) {
			t.Errorf("%v: %v", test.err, got)
		}
	}
}

func TestHostAddresses(t *testing.T) {
	if got := reachedAt(&net.TCPAddr{IP: net.IPv4zero, Port: 9}); strings.HasPrefix(got, "0.0.0.0") {
		t.Errorf("a device cannot dial %s", got)
	}
	for address, want := range map[string]string{
		fmt.Sprintf("192.0.2.7:%d", host.DefaultPort): "192.0.2.7", "192.0.2.7:9": "192.0.2.7:9",
	} {
		if got := shortAddress(address); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

// Nobody at a conversation, and nothing running in it, for as long as it
// waits: it ends. While someone is there it does not.
func TestAConversationLeftAloneEnds(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	there := make(chan int, 1)
	there <- 1
	windows := func() int {
		n := <-there
		there <- n
		return n
	}
	go endWhenLeftAlone(ctx, &appTUI.Agent{}, 80*time.Millisecond, windows, cancel)
	time.Sleep(300 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("ended with a window open")
	}
	<-there
	there <- 0
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), errLeftAlone) {
		t.Errorf("ended by %v", context.Cause(ctx))
	}
}
