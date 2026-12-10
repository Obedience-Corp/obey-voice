package brain

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// obeyLookupTimeout bounds the startup read of Obey's providers. It reads
// daemon metadata only, so it is quick when the daemon is up.
const obeyLookupTimeout = 3 * time.Second

// obeyOnDevice records the Obey provider profiles that Obey reported keep what
// they are sent on this machine. A profile missing from it is hosted: only the
// daemon's word drops the hosted notice.
var obeyOnDevice = struct {
	sync.RWMutex
	profiles map[string]bool
}{profiles: map[string]bool{}}

// RecordObeyProviders replaces the record with Obey's provider inventory.
func RecordObeyProviders(providers []obey.ProviderInfo) {
	profiles := map[string]bool{}
	for _, p := range providers {
		if p.OnDevice != nil && *p.OnDevice {
			profiles[strings.TrimSpace(p.ID)] = true
		}
	}
	obeyOnDevice.Lock()
	obeyOnDevice.profiles = profiles
	obeyOnDevice.Unlock()
}

// LearnObeyProviders reads Obey's providers once, when cfg uses an Obey
// brain, so a persona on a local Obey profile is not called hosted. Any failure
// leaves every Obey profile hosted.
func LearnObeyProviders(ctx context.Context, cfg *config.Config) {
	if cfg == nil || (normalizeProvider(cfg.BrainProvider) != "obey" && strings.TrimSpace(cfg.ObeyProvider) == "") {
		return
	}
	client, err := obey.NewClientFromPath(obey.WithSocket(cfg.ObeySocket), obey.WithWorkingDirectory(config.WorkDirFrom(cfg)))
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(ctx, obeyLookupTimeout)
	defer cancel()
	catalog, err := client.Providers(ctx)
	if err != nil || catalog == nil {
		return
	}
	RecordObeyProviders(catalog.Providers)
}

// HostedFor reports whether a persona on provider, with obeyProfile as its
// Obey provider profile, sends conversation text off this machine. It is
// IsHosted, except that an Obey persona on a profile Obey reported on device
// is not hosted.
func HostedFor(provider, obeyProfile string) bool {
	if normalizeProvider(provider) == "obey" {
		obeyOnDevice.RLock()
		local := obeyOnDevice.profiles[strings.TrimSpace(obeyProfile)]
		obeyOnDevice.RUnlock()
		if local {
			return false
		}
	}
	return IsHosted(provider)
}
