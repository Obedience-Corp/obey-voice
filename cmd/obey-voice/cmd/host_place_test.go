package cmd

import (
	"context"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

type placeListener struct{ net.Listener }

func (placeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 7263} }

// deafNetwork loses what is announced while it is deaf, for good.
type deafNetwork struct {
	mu                        sync.Mutex
	deaf, heard               bool
	announced, looks, restart int
	nearby                    bool
	why                       string
}

func (n *deafNetwork) set(deaf bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.deaf = deaf
	if deaf {
		n.heard = false
	}
}

func (n *deafNetwork) now() (nearby bool, why string, announced, looks, restarts int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nearby, n.why, n.announced, n.looks, n.restart
}

func hearing(t *testing.T, n *deafNetwork) *hostPlace {
	p := &hostPlace{process: &hostctl.Process{}, fingerprint: "0123456789abcdef", name: "desk",
		register: func(string, string, string) (*netapi.Discovery, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.announced++
			n.heard = !n.deaf
			return &netapi.Discovery{}, nil
		},
		find: func(context.Context, string, time.Duration) (string, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.looks++
			if n.heard {
				return "192.0.2.7:7263", nil
			}
			return "", nil
		},
		say: func(nearby bool, why string) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.nearby, n.why = nearby, why
		}}
	if err := p.take(placeListener{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		p.hear(ctx, func() { n.mu.Lock(); n.restart++; n.mu.Unlock() })
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return p
}

func TestAHostThatIsNotHeardAnnouncesItselfAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &deafNetwork{deaf: true}
		hearing(t, n)
		time.Sleep(followEvery / 2)
		if nearby, _, announced, _, _ := n.now(); !nearby || announced != 1 {
			t.Fatal("one miss is no reason to do anything")
		}
		time.Sleep(4 * followEvery)
		if nearby, why, announced, _, _ := n.now(); nearby || why == "" || announced < 4 {
			t.Fatalf("not heard: nearby %v, says %q, announced %d times", nearby, why, announced)
		}
		// The person lets it. What was announced before stays lost.
		n.set(false)
		time.Sleep(3 * followEvery)
		nearby, why, announced, _, restarts := n.now()
		if !nearby || why != "" || restarts != 0 {
			t.Fatalf("let: nearby %v, says %q, %d restarts", nearby, why, restarts)
		}
		time.Sleep(10 * hearEvery)
		if _, _, again, _, _ := n.now(); again != announced {
			t.Error("a host that is heard announced itself again")
		}
		// It is lost later on.
		n.set(true)
		time.Sleep(hearEvery + 2*followEvery)
		if nearby, why, _, _, _ := n.now(); nearby || why == "" {
			t.Fatal("a later loss went unnoticed")
		}
		n.set(false)
		time.Sleep(2 * followEvery)
		if nearby, why, _, _, _ := n.now(); !nearby || why != "" {
			t.Fatal("it did not come back after a later loss")
		}
	})
}

func TestAHostLongNotHeardTriesANewProcessAndSlowsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &deafNetwork{deaf: true}
		hearing(t, n)
		time.Sleep(unheardLong - followEvery)
		if _, _, _, _, restarts := n.now(); restarts != 0 {
			t.Fatal("restarted too soon")
		}
		time.Sleep(3 * followEvery)
		_, _, before, _, restarts := n.now()
		if restarts == 0 {
			t.Fatal("it never tried a new process")
		}
		// The restart was refused: a conversation is open.
		time.Sleep(10 * unheardEvery)
		if _, _, after, _, _ := n.now(); after-before > 11 || after-before < 9 {
			t.Errorf("announced %d more times in %v", after-before, 10*unheardEvery)
		}
	})
}

func TestAQuietHostNeitherLooksNorAnnounces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &deafNetwork{deaf: true}
		p := hearing(t, n)
		p.leave()
		_, _, announced, looks, _ := n.now()
		time.Sleep(5 * time.Minute)
		if _, _, a, l, restarts := n.now(); a != announced || l > looks+1 || restarts != 0 {
			t.Errorf("after it left: announced %d, looked %d, restarted %d", a-announced, l-looks, restarts)
		}
	})
}
