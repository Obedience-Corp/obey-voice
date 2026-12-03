package presence

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// notifyTimeout bounds one notification. A desktop with no notification
// service must not hold up the conversation.
const notifyTimeout = 3 * time.Second

// Desktop returns a Notifier for this desktop, or nil where there is no
// way to raise one. Notifications are sent without waiting: they are a
// courtesy, and a failure to show one is not reported.
func Desktop(app string) Notifier {
	var command func(title, body string) []string
	switch runtime.GOOS {
	case "linux":
		if _, err := exec.LookPath("notify-send"); err != nil {
			return nil
		}
		command = func(title, body string) []string {
			return []string{"notify-send", "--app-name=" + app, "--", title, body}
		}
	case "darwin":
		if _, err := exec.LookPath("osascript"); err != nil {
			return nil
		}
		command = func(title, body string) []string {
			script := "display notification " + appleQuote(body) + " with title " + appleQuote(title)
			return []string{"osascript", "-e", script}
		}
	default:
		return nil
	}
	return func(title, body string) {
		args := command(title, body)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
			defer cancel()
			_ = exec.CommandContext(ctx, args[0], args[1:]...).Run()
		}()
	}
}

// appleQuote writes s as an AppleScript string. Only the backslash and the
// double quote are special there; everything else, including text that is
// not ASCII, goes through as it is.
func appleQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
