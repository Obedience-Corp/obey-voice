package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sync"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

// pictures are those of a conversation on another computer, brought here once
// each so that the chat screen shows and opens files of this computer. They
// are forgotten with the conversation.
type pictures struct {
	dial func(context.Context) (*agentlink.Conn, error)
	// came is called for each picture that is here now, or will not be.
	came func()

	mu     sync.Mutex
	dir    string
	want   []chatmedia.Ref
	have   map[string]string // by ID, the file, or "" while it is wanted
	failed map[string]string // by ID, why there is none
	wake   chan struct{}
	done   chan struct{}
}

func newPictures(dial func(context.Context) (*agentlink.Conn, error), came func()) *pictures {
	return &pictures{
		dial: dial, came: came, have: map[string]string{}, failed: map[string]string{},
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

func (p *pictures) start(ctx context.Context) {
	go func() {
		defer close(p.done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.wake:
				p.fetch(ctx)
			}
		}
	}()
}

// close forgets them, after the context of start has ended.
func (p *pictures) close() {
	<-p.done
	if p.dir != "" {
		for _, path := range p.have {
			if path != "" {
				_ = os.Remove(path)
			}
		}
		_ = os.Remove(p.dir)
	}
}

// place gives each picture in a state the path of its file here. One that has
// not come yet has none, and is sent for.
func (p *pictures) place(value any) {
	switch value := value.(type) {
	case []any:
		for _, one := range value {
			p.place(one)
		}
	case map[string]any:
		id, _ := value["id"].(string)
		format, _ := value["format"].(string)
		if _, picture := value["path"].(string); picture && format != "" {
			value["path"], value["problem"] = p.at(chatmedia.Ref{ID: id, Name: id, Format: format})
			return
		}
		for _, one := range value {
			p.place(one)
		}
	}
}

func (p *pictures) at(r chatmedia.Ref) (path, problem string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	path, known := p.have[r.ID]
	if !known {
		p.have[r.ID] = ""
		p.want = append(p.want, r)
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
	return path, p.failed[r.ID]
}

func (p *pictures) next() (chatmedia.Ref, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.want) == 0 {
		return chatmedia.Ref{}, false
	}
	return p.want[0], true
}

// fetch brings what is wanted, over a link of its own so that a large picture
// holds up nothing else, and again over another when that one is lost.
func (p *pictures) fetch(ctx context.Context) {
	for {
		if _, more := p.next(); !more {
			return
		}
		conn, err := agentlink.Redial(ctx, p.dial)
		if err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		p.bring(conn)
		stop()
		_ = conn.Close()
		if ctx.Err() != nil {
			return
		}
	}
}

func (p *pictures) bring(conn *agentlink.Conn) {
	for {
		r, more := p.next()
		if !more {
			return
		}
		data, err := conn.Picture(r.ID, r.Format)
		if errors.Is(err, agentlink.ErrCutOff) {
			return
		}
		path := ""
		if err == nil {
			path, err = p.keep(r, data)
		}
		p.mu.Lock()
		p.want, p.have[r.ID] = p.want[1:], path
		if err != nil {
			p.failed[r.ID] = err.Error()
		}
		p.mu.Unlock()
		p.came()
	}
}

func (p *pictures) keep(r chatmedia.Ref, data []byte) (string, error) {
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != r.ID {
		return "", errors.New("The picture did not arrive whole")
	}
	if p.dir == "" {
		dir, err := os.MkdirTemp("", "obey-voice-pictures-")
		if err != nil {
			return "", err
		}
		p.dir = dir
	}
	path := chatmedia.Store{Dir: p.dir}.Path(r)
	if path == "" {
		return "", errors.New("That is not a picture")
	}
	return path, os.WriteFile(path, data, 0o600)
}
