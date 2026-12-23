//go:build !integration

package cmd

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/coder/websocket"
)

var (
	connectCACert      string
	connectToken       string
	connectFingerprint string
	connectAudioOut    string
)

// runConnectLines is `connect --lines`: a line-by-line client of `serve`, for
// looking at its protocol.
func runConnectLines(addr string) error {
	ctx, cancel := signalContext()
	defer cancel()

	tlsConfig, err := connectTLSConfig(connectCACert, connectFingerprint)
	if err != nil {
		return err
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	defer transport.CloseIdleConnections()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+connectToken)
	ws, _, err := websocket.Dial(ctx, "wss://"+addr+"/v1/stream", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
		HTTPHeader: header,
	})
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(int64(netapi.MaxStreamReadBytes))

	var audioFile *os.File
	if connectAudioOut != "" {
		audioFile, err = os.OpenFile(connectAudioOut, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("open --audio-out: %w", err)
		}
		defer audioFile.Close()
	}

	fmt.Printf("  %s %s\n", titleStyle.Render("Connected:"), addr)
	fmt.Println(dimStyle.Render("  Type to talk • /interrupt • /clear • /audio on|off • /quit"))
	if connectAudioOut != "" {
		fmt.Println(dimStyle.Render("  Writing raw PCM to " + connectAudioOut))
	}
	fmt.Println()

	// --audio-out implies stream mode so the file receives chunks without
	// requiring an explicit /audio on.
	if connectAudioOut != "" {
		optIn, _ := json.Marshal(map[string]any{"type": "audio_output", "mode": "stream", "binary": true})
		if err := ws.Write(ctx, websocket.MessageText, optIn); err != nil {
			return fmt.Errorf("enable audio stream: %w", err)
		}
	}

	go printStream(ctx, ws, audioFile)

	// Read stdin off the main select so the first Ctrl+C (ctx cancel) can
	// close the WebSocket immediately instead of wedging on Scan.
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			scanErr <- err
			return
		}
		close(lines)
	}()

	for {
		select {
		case <-ctx.Done():
			_ = ws.Close(websocket.StatusNormalClosure, "interrupted")
			return ctx.Err()
		case err := <-scanErr:
			return err
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}

			var msg any = map[string]string{"type": "text_input", "text": line}
			switch {
			case line == "/quit" || line == "/q" || line == "/exit":
				return nil
			case line == "/interrupt" || line == "/i":
				msg = map[string]string{"type": "interrupt"}
			case line == "/clear" || line == "/c":
				msg = map[string]string{"type": "clear_history"}
			case line == "/audio" || line == "/audio on" || line == "/stream":
				msg = map[string]any{"type": "audio_output", "mode": "stream", "binary": true}
				fmt.Println(dimStyle.Render("  audio stream: on (binary PCM)"))
			case line == "/audio off":
				msg = map[string]string{"type": "audio_output", "mode": "off"}
				fmt.Println(dimStyle.Render("  audio stream: off"))
			}

			data, err := json.Marshal(msg)
			if err != nil {
				return err
			}
			if err := ws.Write(ctx, websocket.MessageText, data); err != nil {
				return fmt.Errorf("connection lost: %w", err)
			}
		}
	}
}

// printStream renders incoming envelopes until the connection or ctx dies.
// When audioFile is non-nil, decoded pcm_s16le payloads are appended to it.
func printStream(ctx context.Context, ws *websocket.Conn, audioFile *os.File) {
	var audioMu sync.Mutex
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				fmt.Println(dimStyle.Render("  disconnected"))
			}
			return
		}
		if typ == websocket.MessageBinary {
			_, rate, raw, ok := netapi.ParseBinaryAudioChunk(data)
			if !ok {
				continue
			}
			if audioFile != nil {
				audioMu.Lock()
				_, _ = audioFile.Write(raw)
				audioMu.Unlock()
			}
			fmt.Printf("  %s %d B @ %d Hz\n", dimStyle.Render("audio_chunk"), len(raw), rate)
			continue
		}
		var env map[string]any
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}

		asString := func(key string) string {
			s, _ := env[key].(string)
			return s
		}

		switch env["type"] {
		case "user_input":
			fmt.Printf("  %s %s\n", keyStyle.Render("You:"), asString("text"))
		case "response_ready":
			fmt.Printf("  %s %s\n\n", activeStyle.Render("Agent:"), asString("response"))
		case "thinking_started":
			fmt.Println(dimStyle.Render("  ● thinking..."))
		case "conversation_cleared":
			fmt.Println(dimStyle.Render("  Conversation cleared."))
		case "turn_interrupted":
			fmt.Println(dimStyle.Render("  turn interrupted (" + asString("reason") + ")"))
		case "audio_output_ack":
			fmt.Println(dimStyle.Render("  audio stream: " + asString("mode") + " (acked)"))
		case "audio_chunk":
			b64, _ := env["data"].(string)
			rate, _ := env["sample_rate"].(float64)
			raw, err := base64.StdEncoding.DecodeString(b64)
			n := 0
			if err == nil {
				n = len(raw)
				if audioFile != nil {
					audioMu.Lock()
					_, _ = audioFile.Write(raw)
					audioMu.Unlock()
				}
			}
			fmt.Printf("  %s %d B @ %.0f Hz\n", dimStyle.Render("audio_chunk"), n, rate)
		case "audio_end":
			fmt.Println(dimStyle.Render("  audio_end (" + asString("reason") + ")"))
		case "error":
			fmt.Printf("  %s %s\n", failStyle.Render("Error:"), asString("message"))
		case "info":
			fmt.Println(dimStyle.Render("  " + asString("message")))
		}
	}
}
