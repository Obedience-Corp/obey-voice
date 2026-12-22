package audiocpp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Device is what the installed engine will run on.
type Device struct {
	Backend     string // metal, cuda, vulkan or cpu
	Index       int
	Description string
	FreeBytes   int64
	// HostFreeBytes is the system memory available beside it.
	HostFreeBytes int64
}

type listedDevice struct {
	Backend     string `json:"backend"`
	Index       int    `json:"index"`
	Description string `json:"description"`
	Type        string `json:"type"` // gpu, igpu, cpu or accel
	Memory      *struct {
		FreeBytes int64 `json:"free_bytes"`
	} `json:"memory"`
}

// DetectDevice asks the engine which devices it can use. Each package is built
// for one backend, so the engine knows better than a guess about the machine.
func DetectDevice(ctx context.Context, binary string) (Device, error) {
	out, err := exec.CommandContext(ctx, binary, "--list-devices", "--json").Output()
	if err != nil {
		if ctx.Err() != nil {
			return Device{}, ctx.Err()
		}
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) > 0 {
			return Device{}, fmt.Errorf("the audio.cpp engine at %s does not run here: %w: %s", binary, err, lastLine(string(exit.Stderr)))
		}
		return Device{}, fmt.Errorf("the audio.cpp engine at %s does not run here: %w", binary, err)
	}
	var report struct {
		Devices []listedDevice `json:"devices"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		return Device{}, fmt.Errorf("read the audio.cpp device list: %w", err)
	}
	return chooseDevice(report.Devices, packageBackend(binary))
}

// chooseDevice prefers a graphics card over an integrated GPU, then the one
// with the most free memory. The CPU is used only when the installed package is
// the CPU one: a GPU package that finds no GPU has a driver problem, and
// quietly running many times slower would hide it.
func chooseDevice(listed []listedDevice, packaged string) (Device, error) {
	rank := map[string]int{"gpu": 2, "igpu": 1}
	if packaged == "cpu" {
		rank["cpu"] = 1
	}
	usable := slices.DeleteFunc(slices.Clone(listed), func(d listedDevice) bool {
		return rank[d.Type] == 0 || d.Backend == ""
	})
	if len(usable) == 0 {
		return Device{}, fmt.Errorf("the installed audio.cpp engine is built for %s and found no GPU it can use: check the graphics driver, or install the package that matches this machine", cmp.Or(packaged, "a GPU"))
	}
	best := slices.MaxFunc(usable, func(a, b listedDevice) int {
		return cmp.Or(cmp.Compare(rank[a.Type], rank[b.Type]), cmp.Compare(a.free(), b.free()))
	})
	var hostFree int64
	if i := slices.IndexFunc(listed, func(d listedDevice) bool { return d.Type == "cpu" }); i >= 0 {
		hostFree = listed[i].free()
	}
	return Device{
		Backend: best.Backend, Index: best.Index, Description: best.Description,
		FreeBytes: best.free(), HostFreeBytes: hostFree,
	}, nil
}

func (d listedDevice) free() int64 {
	if d.Memory == nil {
		return 0
	}
	return d.Memory.FreeBytes
}

// packageBackend is the backend install.json says this engine was built for,
// or "" when the engine did not come from a package.
func packageBackend(binary string) string {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(binary), "..", "install.json"))
	if err != nil {
		return ""
	}
	var install struct {
		Backend string `json:"backend_hint"`
	}
	if json.Unmarshal(raw, &install) != nil {
		return ""
	}
	return install.Backend
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
