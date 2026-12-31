package tui

import (
	"image"
	"image/color"
	"image/draw"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

// scanInk is black on white whatever the terminal's colours are: a camera
// needs the contrast, and some do not read it the other way round.
const scanInk, scanInkOff = "\x1b[38;5;16;48;5;231m", "\x1b[39;49m"

// scanBlocks draws two rows of squares in each line of text.
func scanBlocks(squares []string) []string {
	dark := func(y, x int) bool { return y < len(squares) && squares[y][x] == '1' }
	lines := make([]string, 0, (len(squares)+1)/2)
	for y := 0; y < len(squares); y += 2 {
		var line strings.Builder
		line.WriteString(scanInk)
		for x := range squares[y] {
			switch top, bottom := dark(y, x), dark(y+1, x); {
			case top && bottom:
				line.WriteRune('█')
			case top:
				line.WriteRune('▀')
			case bottom:
				line.WriteRune('▄')
			default:
				line.WriteByte(' ')
			}
		}
		line.WriteString(scanInkOff)
		lines = append(lines, line.String())
	}
	return lines
}

// scanImage draws the squares at one whole size in the middle of a picture.
func scanImage(squares []string, width, height int) image.Image {
	img := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.White, color.Black})
	side := min(width, height) / len(squares)
	left, top := (width-side*len(squares))/2, (height-side*len(squares))/2
	for y, row := range squares {
		for x := range row {
			if row[x] == '1' {
				at := image.Rect(0, 0, side, side).Add(image.Pt(left+x*side, top+y*side))
				draw.Draw(img, at, image.Black, image.Point{}, draw.Src)
			}
		}
	}
	return img
}

// scanCode is the code to show, if one is on the screen now.
func (m hostModel) scanCode() (hostctl.Code, bool) {
	code := m.status.Code
	shown := m.known && m.status.On && (m.byCode || !m.status.Nearby)
	if !shown || code == nil || code.Expired() {
		return hostctl.Code{}, false
	}
	return *code, true
}

// scanBox is the cells a real picture of the squares takes. The picture is
// smaller than blocks of text, so it also fits a small window.
func (m hostModel) scanBox(code hostctl.Code, squares []string) mediaBox {
	if m.graphics == nil {
		return mediaBox{}
	}
	rows := 12
	if m.height >= 34 {
		rows = 16
	}
	cw, ch := int(m.graphics.cellW.Load()), int(m.graphics.cellH.Load())
	if cw <= 0 || ch <= 0 || rows*ch < 3*len(squares) {
		return mediaBox{}
	}
	return mediaBox{id: "scan " + code.Scan(), cols: (rows*ch + cw - 1) / cw, rows: rows}
}

// scanRows shows the code for a camera, or says what it would take to.
func (m hostModel) scanRows(code hostctl.Code) []setupRow {
	squares := code.Squares()
	if squares == nil {
		return nil
	}
	if box := m.scanBox(code, squares); m.media.placed[box] != 0 {
		return []setupRow{{art: strings.Split(mediaPlaceholders(m.media.placed[box], box.cols, box.rows), "\n"), indent: 1}}
	}
	art := scanBlocks(squares)
	// The title, the keys at the bottom and the choice under it are shown too.
	if (m.width > 0 && m.width < len(squares)+6) || (m.height > 0 && m.height < len(art)+7) {
		return []setupRow{setupText("Make this window larger to see a QR code to scan.")}
	}
	return []setupRow{{art: art, indent: 1}}
}

// syncScan has the terminal hold the picture of the code on the screen, and
// no other.
func (m *hostModel) syncScan() tea.Cmd {
	if m.graphics == nil {
		return nil
	}
	var want []mediaWant
	if code, ok := m.scanCode(); ok {
		squares := code.Squares()
		if box := m.scanBox(code, squares); box.id != "" && squares != nil {
			cw, ch := int(m.graphics.cellW.Load()), int(m.graphics.cellH.Load())
			want = append(want, mediaWant{box: box, img: scanImage(squares, box.cols*cw, box.rows*ch)})
		}
	}
	return m.graphics.syncWants(mediaOwnerHost, &m.media, want)
}

func (m *hostModel) adoptGraphics(g *mediaGraphics) {
	m.graphics, m.media.placed = g, nil
	if g != nil {
		m.media.wantSignature = "stale"
	}
}

func (m *hostModel) releaseGraphics() tea.Cmd {
	if m.graphics == nil {
		return nil
	}
	return m.graphics.syncWants(mediaOwnerHost, &m.media, nil)
}
