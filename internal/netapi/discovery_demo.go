package netapi

import (
	"context"
	"encoding/json"
	"os"
	"time"
)

// demoNetwork is a file that stands in for announcements on the local network,
// so that a recording or a test shows no real computer, and none sees it.
func demoNetwork() string { return os.Getenv("OBEY_VOICE_DEMO_NETWORK") }

func announceInDemo(path string, host NearbyHost) error {
	data, err := json.Marshal([]NearbyHost{host})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func browseDemo(ctx context.Context, path string, each func(NearbyHost)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var hosts []NearbyHost
	if err := json.Unmarshal(data, &hosts); err != nil {
		return err
	}
	for _, h := range hosts {
		each(h)
	}
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
	}
	return nil
}
