package hostctl

import (
	"strings"
	"testing"
)

func TestScanIsTheAddressAndCodeInFewSquares(t *testing.T) {
	c := Code{Address: "desk.local:7263", Code: "482913-abcd-EFGH-JKLM-NPQR"}
	if got, want := c.Scan(), "OBEY-VOICE:DESK.LOCAL:7263/482913-ABCD-EFGH-JKLM-NPQR"; got != want {
		t.Errorf("Scan() = %q, want %q", got, want)
	}
	c.Address = "192.168.100.200:65535"
	rows := c.Squares()
	// Version 3, which is 29 squares, and the margin on both sides.
	if len(rows) != 33 {
		t.Fatalf("%d rows, want 33", len(rows))
	}
	for i, row := range rows {
		if len(row) != 33 || strings.Trim(row, "01") != "" {
			t.Errorf("row %d is %q", i, row)
		}
	}
	if empty := strings.Repeat("0", 33); rows[0] != empty || rows[1] != empty || rows[32] != empty {
		t.Error("the margin is not empty")
	}
	if (Code{}).Squares() != nil {
		t.Error("squares without a code")
	}
}
