package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

func withCode(code string) hostctl.Status {
	s := nearby()
	s.Code = &hostctl.Code{Code: code, Address: "192.0.2.7:7263", Expires: time.Now().Add(time.Minute)}
	return s
}

func TestTheCodeCanBeScannedWithoutGraphics(t *testing.T) {
	m, _ := hostScreen(t)
	m.width, m.height = 80, 24
	m = told(m, withCode("482913-ABCD-EFGH-JKMN-PQRS"))
	if strings.Contains(m.View(), scanInk) {
		t.Error("a code nobody asked for is shown")
	}
	m.byCode, m.at = true, hostRowCopy
	whole := scanBlocks(m.status.Code.Squares())
	view := m.View()
	for i, line := range whole {
		if !strings.Contains(view, line) {
			t.Fatalf("line %d of the QR code is cut or missing at 80x24:\n%s", i, ansi.Strip(view))
		}
	}
	m.height = 18
	wantText(t, m.View(), "Make this window larger")
	m.width, m.height = 30, 60
	wantText(t, m.View(), "Make this window larger")
	m.status.Code.Expires = time.Now().Add(-time.Second)
	m.width = 80
	if strings.Contains(m.View(), scanInk) {
		t.Error("an expired code can still be scanned")
	}
}

func TestATerminalWithGraphicsGetsOnePictureOfTheCode(t *testing.T) {
	m, _ := hostScreen(t)
	m.width, m.height = 80, 24
	g, out := testGraphics(8, 16)
	m.adoptGraphics(g)
	place := func(s hostctl.Status) {
		t.Helper()
		m, _ = m.onStatus(hostctl.Update{Status: s})
		if cmd := m.syncScan(); cmd != nil {
			m, _ = m.Update(cmd())
		}
	}
	m.byCode = true
	place(withCode("482913-ABCD-EFGH-JKMN-PQRS"))
	if len(g.sent) != 1 || strings.Contains(m.View(), scanInk) {
		t.Fatalf("%d pictures sent, blocks shown: %v", len(g.sent), strings.Contains(m.View(), scanInk))
	}
	first := out.String()
	place(withCode("111111-ABCD-EFGH-JKMN-PQRS"))
	if len(g.sent) != 1 || !strings.Contains(strings.TrimPrefix(out.String(), first), "a=d") {
		t.Error("the picture of the old code is kept")
	}
	m, _ = m.Update(m.releaseGraphics()())
	if len(g.sent) != 0 {
		t.Error("the picture is kept after leaving")
	}
}
