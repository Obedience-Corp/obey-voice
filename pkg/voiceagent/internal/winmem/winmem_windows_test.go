package winmem

import "testing"

func TestPhysical(t *testing.T) {
	total, available, ok := Physical()
	if !ok || total < 1<<30 || available == 0 || available > total {
		t.Fatal(total, available, ok)
	}
}
