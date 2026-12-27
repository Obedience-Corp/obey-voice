// Package sentence turns short texts into vectors that lie close together when
// the texts mean something similar. The model runs in this process.
package sentence

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/onnxrt"
)

// The files of a model, in its folder.
const (
	ModelFile = "model.onnx"
	VocabFile = "vocab.txt"
)

// ErrNotInstalled says that the folder does not have the model yet.
var ErrNotInstalled = errors.New("the sentence model is not installed")

// Model is loaded on first use and kept. Safe for concurrent use.
type Model struct {
	dir string

	mu      sync.Mutex
	tokens  *tokenizer
	env     *onnxrt.Env
	session *onnxrt.Session
}

// New names the folder of a model without reading it.
func New(dir string) *Model { return &Model{dir: dir} }

// Close frees the model. A later Embed loads it again.
func (m *Model) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeLocked()
}

func (m *Model) closeLocked() {
	if m.session != nil {
		m.session.Close()
	}
	if m.env != nil {
		m.env.Close()
	}
	m.tokens, m.session, m.env = nil, nil, nil
}

func (m *Model) loadLocked() (err error) {
	if m.session != nil {
		return nil
	}
	defer func() {
		if err != nil {
			m.closeLocked()
		}
	}()
	path := filepath.Join(m.dir, ModelFile)
	if m.tokens, err = newTokenizer(filepath.Join(m.dir, VocabFile)); err == nil {
		_, err = os.Stat(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w in %s", ErrNotInstalled, m.dir)
	}
	if err != nil {
		return err
	}
	if m.env, err = onnxrt.NewEnv(); err != nil {
		return err
	}
	m.session, err = onnxrt.NewSession(m.env, path, 2, 1, []string{"last_hidden_state"})
	return err
}

// Embed gives one vector for each text. Vectors have length 1.
func (m *Model) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.loadLocked(); err != nil {
		return nil, err
	}
	vectors := make([][]float32, len(texts))
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vector, err := m.embedLocked(text)
		if err != nil {
			return nil, fmt.Errorf("embed text %d: %w", i, err)
		}
		vectors[i] = vector
	}
	return vectors, nil
}

func (m *Model) embedLocked(text string) ([]float32, error) {
	ids := m.tokens.encode(text)
	n := int64(len(ids))
	mask := make([]int64, n)
	for i := range mask {
		mask[i] = 1
	}
	out, err := m.session.Run(map[string]*onnxrt.Tensor{
		"input_ids":      {I64: ids, Shape: []int64{1, n}},
		"attention_mask": {I64: mask, Shape: []int64{1, n}},
		"token_type_ids": {I64: make([]int64, n), Shape: []int64{1, n}},
	})
	if err != nil {
		return nil, err
	}
	if len(out) != 1 || len(out[0].Shape) != 3 || out[0].Shape[1] != n || int64(len(out[0].Data)) != n*out[0].Shape[2] {
		return nil, errors.New("the sentence model gave an unexpected shape")
	}
	return mean(out[0].Data, int(out[0].Shape[2])), nil
}
