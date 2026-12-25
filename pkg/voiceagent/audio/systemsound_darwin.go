//go:build darwin

package audio

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework ScreenCaptureKit -framework CoreMedia -framework CoreGraphics -framework Foundation
#include <stdint.h>
#include <stdlib.h>

int obeyMayRecordSystemSound(void);
void *obeyStartSystemSound(uintptr_t sink, int rate, char **problem);
void obeyStopSystemSound(void *recorder);
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"runtime/cgo"
	"unsafe"
)

const systemSoundRate = 48000

type systemSoundSink struct {
	onBlock func([]float32)
	stopped chan error
}

//export obeySystemSoundBlock
func obeySystemSoundBlock(sink C.uintptr_t, left, right *C.float, count C.int) {
	s := cgo.Handle(sink).Value().(*systemSoundSink)
	l, r := unsafe.Slice(left, int(count)), unsafe.Slice(right, int(count))
	mono := make([]float32, len(l))
	for i := range mono {
		mono[i] = float32(l[i]+r[i]) / 2
	}
	s.onBlock(mono)
}

//export obeySystemSoundStopped
func obeySystemSoundStopped(sink C.uintptr_t, problem *C.char) {
	s := cgo.Handle(sink).Value().(*systemSoundSink)
	select {
	case s.stopped <- errors.New(C.GoString(problem)):
	default:
	}
}

// RecordSystemSound records what this computer plays, apart from Obey Voice's
// own sound, until ctx ends, and returns the rate it recorded at. onBlock owns
// the slice it is given and runs on a thread of the system's.
//
// ScreenCaptureKit is used rather than a Core Audio process tap: a tap needs a
// permission macOS only asks for when the app declares it, which terminals do
// not, and records silence without it.
func RecordSystemSound(ctx context.Context, onBlock func([]float32)) (int, error) {
	if err := DevicesOff(); err != nil {
		return 0, err
	}
	if C.obeyMayRecordSystemSound() == 0 {
		return 0, ErrSystemSoundNotAllowed
	}
	sink := &systemSoundSink{onBlock: onBlock, stopped: make(chan error, 1)}
	handle := cgo.NewHandle(sink)
	defer handle.Delete()
	var problem *C.char
	recorder := C.obeyStartSystemSound(C.uintptr_t(handle), systemSoundRate, &problem)
	if recorder == nil {
		defer C.free(unsafe.Pointer(problem))
		return 0, fmt.Errorf("record this computer's sound: %s", C.GoString(problem))
	}
	defer C.obeyStopSystemSound(recorder)
	select {
	case <-ctx.Done():
		return systemSoundRate, nil
	case err := <-sink.stopped:
		return systemSoundRate, fmt.Errorf("this computer's sound stopped: %w", err)
	}
}
