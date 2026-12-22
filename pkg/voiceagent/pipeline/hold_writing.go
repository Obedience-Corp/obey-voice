package pipeline

import (
	"context"
	"strings"
	"time"
)

// chatModelPause is how long the chat model has to be quiet before held speech
// goes out. A local model leaves far less than this between tokens; a tool call
// leaves more, and the GPU is free while it runs.
const chatModelPause = 400 * time.Millisecond

// holdWhileWriting passes a reply on only when the model stops producing it: at
// the end, or at a pause. It is for a voice that cannot keep up while the model
// is using the same GPU.
func holdWhileWriting(ctx context.Context, in <-chan string, pause time.Duration) <-chan string {
	out := make(chan string, 1)
	go func() {
		defer close(out)
		var held strings.Builder
		quiet := time.NewTimer(pause)
		quiet.Stop()
		defer quiet.Stop()
		release := func() bool {
			if held.Len() == 0 {
				return true
			}
			select {
			case out <- held.String():
				held.Reset()
				return true
			case <-ctx.Done():
				return false
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-in:
				if !ok {
					release()
					return
				}
				held.WriteString(chunk)
				quiet.Reset(pause)
			case <-quiet.C:
				if !release() {
					return
				}
			}
		}
	}()
	return out
}
