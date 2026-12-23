// Package winmem reads physical memory on Windows.
package winmem

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// memoryStatus is MEMORYSTATUSEX.
type memoryStatus struct {
	length, load                                             uint32
	total, available                                         uint64
	totalPage, availablePage, totalVirtual, availableVirtual uint64
	availableExtended                                        uint64
}

// Physical returns the total and available physical memory in bytes.
func Physical() (total, available uint64, ok bool) {
	status := memoryStatus{length: uint32(unsafe.Sizeof(memoryStatus{}))}
	if r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); r == 0 {
		return 0, 0, false
	}
	return status.total, status.available, true
}
