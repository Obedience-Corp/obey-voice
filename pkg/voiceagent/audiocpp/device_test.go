package audiocpp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const cpuDevice = `{"backend":"cpu","index":0,"description":"Ryzen","type":"cpu","memory":{"free_bytes":60000000000}}`

func gpu(backend, kind, name string, index, freeGB int) string {
	return fmt.Sprintf(`{"backend":%q,"index":%d,"description":%q,"type":%q,"memory":{"free_bytes":%d}}`, backend, index, name, kind, int64(freeGB)*1e9)
}

func TestChooseDevice(t *testing.T) {
	for _, tc := range []struct {
		name, packaged string
		devices        []string
		want           string // backend:index, or the text of the error
	}{
		{"Mac", "metal", []string{gpu("metal", "gpu", "M4", 0, 100), `{"backend":null,"type":"accel","memory":null}`, cpuDevice}, "metal:0"},
		{"NVIDIA", "cuda", []string{gpu("cuda", "gpu", "RTX", 0, 15), cpuDevice}, "cuda:0"},
		{"card with the most free memory", "vulkan", []string{gpu("vulkan", "gpu", "A", 0, 2), gpu("vulkan", "gpu", "B", 1, 15), cpuDevice}, "vulkan:1"},
		{"card before a roomier integrated GPU", "vulkan", []string{gpu("vulkan", "igpu", "APU", 0, 48), gpu("vulkan", "gpu", "RX", 1, 15)}, "vulkan:1"},
		{"integrated GPU alone", "vulkan", []string{gpu("vulkan", "igpu", "APU", 0, 48), cpuDevice}, "vulkan:0"},
		{"CPU package", "cpu", []string{cpuDevice}, "cpu:0"},
		{"GPU package without a GPU", "cuda", []string{cpuDevice}, "built for cuda and found no GPU"},
		{"unpackaged engine without a GPU", "", []string{cpuDevice}, "found no GPU"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listed []listedDevice
			if err := json.Unmarshal([]byte("["+strings.Join(tc.devices, ",")+"]"), &listed); err != nil {
				t.Fatal(err)
			}
			d, err := chooseDevice(listed, tc.packaged)
			got := fmt.Sprintf("%s:%d", d.Backend, d.Index)
			if err != nil {
				got = err.Error()
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDrama3PlacementFitsTheDevice(t *testing.T) {
	layers := func(backend string, freeGB float64) int {
		t.Helper()
		options, err := drama3Placement(Device{Backend: backend, FreeBytes: int64(freeGB * 1e9)})
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if _, err := fmt.Sscanf(options[0], "moe_cpu_expert_layers=%d", &n); err != nil {
			t.Fatal(err)
		}
		if windowed := slices.Contains(options, "fish_drama3.codec_window_frames=32"); windowed != (n > 0) {
			t.Errorf("%s with %.0f GB: windowed decode = %v with %d CPU layers", backend, freeGB, windowed, n)
		}
		return n
	}
	if n := layers("metal", 100); n != 0 {
		t.Errorf("roomy GPU put %d layers on the CPU, want 0", n)
	}
	if n := layers("cpu", 0); n != 0 {
		t.Errorf("CPU backend split off %d layers, want 0", n)
	}
	if big, small := layers("cuda", 24), layers("vulkan", 16); big < 4 || small < 20 || small <= big || small > 40 {
		t.Errorf("24 GB card: %d layers, 16 GB card: %d; want at least 4 and 20", big, small)
	}
	if _, err := drama3Placement(Device{Backend: "cuda", Description: "RTX", FreeBytes: 2e9}); err == nil || !strings.Contains(err.Error(), "free GPU memory") {
		t.Errorf("2 GB free: error = %v, want a memory explanation", err)
	}
}
