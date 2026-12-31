package hostctl

import (
	"strings"

	"rsc.io/qr"
)

// scanMargin is the empty edge, in squares, that a camera needs around the
// pattern on any background.
const scanMargin = 2

// Scan is the address and code as the app's camera reads them. In capitals
// they take fewer squares, and both mean the same that way.
func (c Code) Scan() string {
	return "OBEY-VOICE:" + strings.ToUpper(c.Address) + "/" + strings.ToUpper(c.Code)
}

// Squares is Scan as a QR code: rows of '1' for a dark square and '0' for a
// light one, with the margin. It is worked out where it is shown, so a host
// from before there was one needs nothing new. It is nil if there is no code.
func (c Code) Squares() []string {
	if c.Code == "" || c.Address == "" {
		return nil
	}
	code, err := qr.Encode(c.Scan(), qr.L)
	if err != nil {
		return nil
	}
	rows := make([]string, 0, code.Size+2*scanMargin)
	for y := -scanMargin; y < code.Size+scanMargin; y++ {
		row := make([]byte, 0, code.Size+2*scanMargin)
		for x := -scanMargin; x < code.Size+scanMargin; x++ {
			square := byte('0')
			if code.Black(x, y) {
				square = '1'
			}
			row = append(row, square)
		}
		rows = append(rows, string(row))
	}
	return rows
}
