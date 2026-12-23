//go:build !windows

package connect

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// announced has the network answer with these, until it is changed.
func announced(c *Computers, hosts func() []netapi.NearbyHost) {
	c.browse = func(ctx context.Context, each func(netapi.NearbyHost)) error {
		for _, h := range hosts() {
			each(h)
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
		return nil
	}
}

func (d *desk) announces() netapi.NearbyHost {
	return netapi.NearbyHost{Name: "desk", Hint: d.creds.Fingerprint[:16], Address: d.address}
}

func search(t *testing.T, from <-chan Search, want func(Search) bool) Search {
	t.Helper()
	var last Search
	for {
		select {
		case s, ok := <-from:
			if !ok {
				t.Fatalf("it stopped looking, at %+v", last)
			}
			if last = s; want(s) {
				return s
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("never found, at %+v", last)
		}
	}
}

func searched(s Search) bool { return s.Done }

func TestFindAskAndUseWithoutACode(t *testing.T) {
	d, c := newDesk(t), computers(t)
	announced(c, func() []netapi.NearbyHost { return []netapi.NearbyHost{d.announces()} })
	near := c.Nearby(t.Context())
	found := search(t, near, func(s Search) bool { return len(s.Found) == 1 }).Found[0]
	if found.Name != "desk" || found.Known || found.ID != d.creds.Fingerprint[:16] {
		t.Fatalf("%+v", found)
	}

	_, err := c.Ask(t.Context(), found.ID, "laptop")
	wantKind(t, err, NotOpen)
	defer d.requests.Attend()()
	asked, err := c.Ask(t.Context(), found.ID, "laptop")
	if err != nil || asked.Name != "desk" {
		t.Fatalf("%+v, %v", asked, err)
	}
	now := d.request(t)
	if now.Name != "laptop" || now.Digits != asked.Digits {
		t.Fatalf("there %+v, here %+v", now, asked)
	}
	if known, _ := c.List(); len(known) != 0 {
		t.Fatalf("kept before it was allowed: %+v", known)
	}
	answered := make(chan error, 1)
	go func() { answered <- d.requests.Answer(context.Background(), now.ID, true) }()
	to, err := asked.Wait(t.Context())
	if err != nil || to.Name != "desk" || to.ID != found.ID || to.Address != d.address {
		t.Fatalf("%+v, %v", to, err)
	}
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	// Nothing more to do: it can be used at once.
	if _, err := c.Start(t.Context(), to.ID, host.StartRequest{Text: true}); err != nil {
		t.Fatal(err)
	}
	search(t, near, func(s Search) bool { return len(s.Found) == 1 && s.Found[0].Known })
}

func TestWhyAComputerDidNotLetThisOneIn(t *testing.T) {
	d, c := newDesk(t), computers(t)
	defer d.requests.Attend()()
	announced(c, func() []netapi.NearbyHost { return []netapi.NearbyHost{d.announces()} })
	id := search(t, c.Nearby(t.Context()), searched).Found[0].ID
	ask := func(ctx context.Context) *Asked {
		t.Helper()
		asked, err := c.Ask(ctx, id, "laptop")
		if err != nil {
			t.Fatal(err)
		}
		return asked
	}
	asked := ask(t.Context())
	_, err := c.Ask(t.Context(), id, "tablet")
	wantKind(t, err, Waiting)
	if err := d.requests.Answer(t.Context(), d.request(t).ID, false); err != nil {
		t.Fatal(err)
	}
	_, err = asked.Wait(t.Context())
	wantKind(t, err, Declined)

	giveUp, cancel := context.WithCancel(t.Context())
	asked = ask(giveUp)
	d.request(t)
	cancel()
	if _, err := asked.Wait(giveUp); err == nil {
		t.Error("given up, and let in")
	}
	for deadline := time.Now().Add(5 * time.Second); d.requests.Now() != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is still shown there")
		}
	}
	if known, _ := c.List(); len(known) != 0 {
		t.Errorf("kept: %+v", known)
	}
	_, err = c.Ask(t.Context(), "0000000000000000", "laptop")
	wantKind(t, err, Unreachable)
}

// Another computer answers where the one that was chosen said it was.
func TestAComputerWithAnothersAnnouncementIsNotAsked(t *testing.T) {
	d, c := newDesk(t), computers(t)
	leave := d.requests.Attend()
	defer leave()
	lie := d.announces()
	lie.Hint = strings.Repeat("0", 16)
	announced(c, func() []netapi.NearbyHost { return []netapi.NearbyHost{lie} })
	id := search(t, c.Nearby(t.Context()), searched).Found[0].ID
	_, err := c.Ask(t.Context(), id, "laptop")
	wantKind(t, err, OtherComputer)
	if d.requests.Now() != nil {
		t.Error("it was asked")
	}
}

func TestEachComputerIsListedOnceAndThisOneNever(t *testing.T) {
	c := computers(t)
	own, err := netapi.LoadOrCreateCredentials(hostctl.Dir(filepath.Dir(c.dir)))
	if err != nil {
		t.Fatal(err)
	}
	c.own = func() string { return netapi.StoredFingerprint(own.Dir) }
	at := func(name, hint, address string) netapi.NearbyHost {
		return netapi.NearbyHost{Name: name, Hint: strings.Repeat(hint, 16), Address: address}
	}
	hosts := []netapi.NearbyHost{
		at("tower", "b", "192.0.2.2:7263"), at("tower", "b", "198.51.100.2:7263"),
		at("tower", "c", "192.0.2.3:7263"),
		at("\x1b[2J\u202e", "d", "192.0.2.4:7263"),
		at("a\nb"+strings.Repeat("x", 80), "a", "192.0.2.5:7263"),
		{Name: "me", Hint: own.Fingerprint[:16], Address: "192.0.2.9:7263"},
	}
	for i := range 200 { // someone fills the list
		hosts = append(hosts, netapi.NearbyHost{Name: "zz", Hint: strings.Repeat("e", 13) + string([]byte{hexDigit(i >> 8), hexDigit(i >> 4), hexDigit(i)}), Address: "192.0.2.8:1"})
	}
	announced(c, func() []netapi.NearbyHost { return hosts })
	s := search(t, c.Nearby(t.Context()), searched)
	if len(s.Found) != nearbyLimit {
		t.Fatalf("%d are listed", len(s.Found))
	}
	var towers int
	for _, n := range s.Found {
		if n.Name == "tower" {
			towers++
		}
		if n.Name == "me" {
			t.Error("this computer is listed")
		}
		if len([]rune(n.Name)) > 40 || strings.ContainsAny(n.Name, "\x1b\n\u202e") || n.Name == "" {
			t.Errorf("listed as %q", n.Name)
		}
	}
	if towers != 2 {
		t.Errorf("two towers are listed %d times", towers)
	}
}

func hexDigit(n int) byte { return "0123456789abcdef"[n&15] }

func TestAComputerThatWentIsNoLongerListed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := computers(t)
		c.own = func() string { return "" }
		hosts := []netapi.NearbyHost{{Name: "desk", Hint: strings.Repeat("a", 16), Address: "192.0.2.2:7263"}}
		var gone atomic.Bool
		announced(c, func() []netapi.NearbyHost {
			if gone.Load() {
				return nil
			}
			return hosts
		})
		ctx, cancel := context.WithCancel(t.Context())
		from := c.Nearby(ctx)
		for s := range from {
			if len(s.Found) == 1 && s.Done {
				break
			}
		}
		gone.Store(true)
		began := time.Now()
		for s := range from {
			if len(s.Found) == 0 {
				break
			}
		}
		if took := time.Since(began); took < nearbyFor/2 || took > 2*nearbyFor {
			t.Errorf("after %s", took)
		}
		cancel()
		for range from {
		}
		synctest.Wait()
	})
}

func TestAWindowGivesUpWhenItIsDisconnected(t *testing.T) {
	err := explain(&host.Refusal{Status: http.StatusForbidden, Code: host.CodeDisconnected}, "desk")
	wantKind(t, err, Disconnected)
	if !err.(*Error).Final() {
		t.Error("it would go on trying")
	}
}

func TestLookingLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	c := New(dir)
	announced(c, func() []netapi.NearbyHost { return nil })
	search(t, c.Nearby(t.Context()), searched)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Errorf("%v, %v", files, err)
	}
}
