package netapi

import (
	"net"
	"strings"
	"testing"

	"github.com/grandcat/zeroconf"
	"github.com/miekg/dns"
)

// onTheWire is the text as another computer reads it.
func onTheWire(t *testing.T, texts ...string) []string {
	t.Helper()
	m := new(dns.Msg)
	m.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: "a.local.", Rrtype: dns.TypeTXT, Class: dns.ClassINET}, Txt: texts}}
	raw, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Unpack(raw); err != nil {
		t.Fatal(err)
	}
	return m.Answer[0].(*dns.TXT).Txt
}

func entry(instance string, port int, texts []string, addresses ...string) *zeroconf.ServiceEntry {
	e := zeroconf.NewServiceEntry(instance, HostServiceType, "local.")
	e.Port, e.Text = port, texts
	for _, a := range addresses {
		e.AddrIPv4 = append(e.AddrIPv4, net.ParseIP(a))
	}
	return e
}

func TestAHostsNameSurvivesTheNetwork(t *testing.T) {
	const fp = "0123456789abcdef0123456789abcdef"
	for _, name := range []string{"desk", `Ana's "big" \desk\`, "Büro 7 · 書斎", `\048 and \\`, strings.Repeat("é", 150)} {
		got, ok := nearbyHost(entry(hostInstance(name, fp), 7263, onTheWire(t, fingerprintHint(fp), nameHint(name)), "192.0.2.7"))
		want := name
		if len(want) > 200 {
			want = want[:200]
		}
		if !ok || got.Name != want || got.Hint != fp[:16] || got.Address != "192.0.2.7:7263" {
			t.Errorf("%q came as %+v, %v", name, got, ok)
		}
	}
	if a, b := hostInstance("desk", fp), hostInstance("desk", "ff"+fp); a == b {
		t.Errorf("two computers called desk are both %s", a)
	}
	if long := hostInstance("a.b "+strings.Repeat("ü", 90), fp); len(long) > 63 || strings.ContainsAny(long, ". ") {
		t.Errorf("%q cannot be announced", long)
	}
}

func TestOnlyWhatCanBeAHostIsNearby(t *testing.T) {
	const hint = "fp=0123456789abcdef"
	for name, e := range map[string]*zeroconf.ServiceEntry{
		"no hint":       entry("desk", 7263, nil, "192.0.2.7"),
		"a short hint":  entry("desk", 7263, []string{"fp=01"}, "192.0.2.7"),
		"not a hint":    entry("desk", 7263, []string{"fp=0123456789abcdeX"}, "192.0.2.7"),
		"no address":    entry("desk", 7263, []string{hint}),
		"no port":       entry("desk", 0, []string{hint}, "192.0.2.7"),
		"in upper case": entry("desk", 7263, []string{"fp=0123456789ABCDEF"}, "192.0.2.7"),
	} {
		if got, ok := nearbyHost(e); ok {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// An older host has its name only as the instance.
	if got, ok := nearbyHost(entry(`the\ desk`, 7263, []string{hint}, "192.0.2.7")); !ok || got.Name != "the desk" {
		t.Errorf("%+v, %v", got, ok)
	}
}
