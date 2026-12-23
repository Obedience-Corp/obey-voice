package connect

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// Nearby is a computer on the local network that says it lets devices connect.
// It is only what the network says: the digits of Ask prove which it is.
type Nearby struct {
	ID   string `json:"id"` // as Computer's
	Name string `json:"name"`
	// Known says this computer is paired with it already.
	Known bool `json:"known"`
}

// Search is what has been found so far.
type Search struct {
	Found []Nearby `json:"found"`
	// Done says it has looked for long enough to say that there is no other.
	Done bool `json:"done"`
}

// sighting is a computer and where it said it was.
type sighting struct {
	name      string
	addresses map[string]time.Time
}

const (
	// browseFor is how long one look takes, and browseAgain when the next is.
	browseFor   = 3 * time.Second
	browseAgain = 2 * time.Second
	// nearbyFor is how long a computer is listed after it last answered.
	nearbyFor = 15 * time.Second
	// nearbyLimit is how many are listed. Anyone on the network can add some.
	nearbyLimit = 24
)

// Nearby looks for computers on the local network until ctx ends and the
// channel is closed, and sends what it has found each time that changes.
func (c *Computers) Nearby(ctx context.Context) <-chan Search {
	out := make(chan Search)
	go func() {
		defer close(out)
		c.mu.Lock()
		c.near = make(map[string]*sighting)
		c.mu.Unlock()
		found := make(chan netapi.NearbyHost)
		looked := make(chan struct{})
		go func() {
			for ctx.Err() == nil {
				_ = c.browse(ctx, func(host netapi.NearbyHost) {
					select {
					case found <- host:
					case <-ctx.Done():
					}
				})
				select {
				case looked <- struct{}{}:
				case <-ctx.Done():
				}
				select {
				case <-time.After(browseAgain):
				case <-ctx.Done():
				}
			}
		}()
		var last *Search
		done := false
		for {
			now := Search{Found: c.nearby(), Done: done}
			if last == nil || !reflect.DeepEqual(*last, now) {
				select {
				case out <- now:
					last = &now
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case host := <-found:
				c.saw(host)
			case <-looked:
				done = true
			case <-time.After(time.Second):
			}
		}
	}()
	return out
}

func (c *Computers) saw(found netapi.NearbyHost) {
	if own := c.own(); own != "" && strings.HasPrefix(own, found.Hint) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	one := c.near[found.Hint]
	if one == nil {
		if len(c.near) >= nearbyLimit {
			return
		}
		one = &sighting{addresses: make(map[string]time.Time)}
		c.near[found.Hint] = one
	}
	if one.name == "" {
		if one.name = host.PlainName(found.Name); one.name == "" {
			one.name, _, _ = net.SplitHostPort(found.Address)
		}
	}
	if _, seen := one.addresses[found.Address]; seen || len(one.addresses) < 4 {
		one.addresses[found.Address] = time.Now()
	}
}

func (c *Computers) nearby() []Nearby {
	known, _ := c.List()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []Nearby{}
	for id, one := range c.near {
		for address, at := range one.addresses {
			if time.Since(at) > nearbyFor {
				delete(one.addresses, address)
			}
		}
		if len(one.addresses) == 0 {
			delete(c.near, id)
			continue
		}
		out = append(out, Nearby{ID: id, Name: one.name, Known: slices.ContainsFunc(known, func(k Computer) bool { return k.ID == id })})
	}
	slices.SortFunc(out, func(a, b Nearby) int {
		return strings.Compare(strings.ToLower(a.Name)+a.ID, strings.ToLower(b.Name)+b.ID)
	})
	return out
}

// Asked is a request to be let in by a computer, that waits for a person there.
type Asked struct {
	Name string `json:"name"`
	// Digits are what that computer has to show too, for the person to compare.
	Digits  string    `json:"digits"`
	Expires time.Time `json:"expires"`
	// Wait returns once a person there has allowed this device, and it can be
	// used at once. The error says why it was not allowed.
	Wait func(context.Context) (Computer, error) `json:"-"`
}

// Ask asks a computer that Nearby found to let this one in. device is what this
// one is called there. ctx ending gives the request up, also after Ask has
// returned.
func (c *Computers) Ask(ctx context.Context, id, device string) (*Asked, error) {
	c.mu.Lock()
	name, addresses := "That computer", []string{}
	if one := c.near[id]; one != nil {
		name = one.name
		for address := range one.addresses {
			addresses = append(addresses, address)
		}
	}
	c.mu.Unlock()
	slices.Sort(addresses)
	err := errors.New("it is no longer on this network")
	for _, address := range addresses {
		var asked *host.Asked
		if asked, err = host.Ask(ctx, address, id, device); err == nil {
			return &Asked{Name: name, Digits: asked.Digits, Expires: asked.Expires, Wait: func(ctx context.Context) (Computer, error) {
				known, err := asked.Wait(ctx)
				if err != nil {
					return Computer{}, explain(err, name)
				}
				return c.keep(known, device)
			}}, nil
		}
		if errors.Is(err, host.ErrOtherComputer) {
			err = &Error{Kind: OtherComputer, Computer: name, Message: name + " could not be asked: a different computer answered. Try again, or use an address and code", err: err}
		}
		if _, refused := errors.AsType[*host.Refusal](err); refused || ctx.Err() != nil {
			break
		}
	}
	return nil, explain(err, name)
}
