package nativestderr

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func writeNative(t *testing.T, text string) {
	t.Helper()
	data := []byte(text)
	for _, name := range runtimes {
		n, _, _ := windows.NewLazySystemDLL(name).NewProc("_write").Call(2, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
		if int(int32(n)) != len(data) {
			t.Fatalf("%s wrote %d bytes", name, int32(n))
		}
	}
}
