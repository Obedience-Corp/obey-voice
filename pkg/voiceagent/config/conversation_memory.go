package config

import (
	"fmt"
	"slices"
)

// ConversationMemoryModelMax is the conversation window that means "the
// model's own maximum", as voice_worker_num_ctx 0 does for workers.
const ConversationMemoryModelMax = 0

// ConversationMemorySizes are the conversation windows Settings offers, in
// tokens, after ConversationMemoryModelMax. The chosen window is used on every
// runner, lowered to the model's maximum when it asks for more.
var ConversationMemorySizes = []int{8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576}

// ValidConversationMemory reports whether tokens is a window Settings offers.
func ValidConversationMemory(tokens int) bool {
	return tokens == ConversationMemoryModelMax || slices.Contains(ConversationMemorySizes, tokens)
}

// SetConversationMemory changes the floor and ceiling in one locked, atomic
// replacement. The existing surgical writer preserves comments and other keys.
func SetConversationMemory(tokens int) error {
	if !ValidConversationMemory(tokens) {
		return fmt.Errorf("conversation memory must be 0 (the model's maximum) or one of %v tokens", ConversationMemorySizes)
	}
	fileWriteMu.Lock()
	defer fileWriteMu.Unlock()
	path := ConfigFile()
	release, err := openConfigForWrite(path, "ollama_num_ctx")
	if err != nil {
		return err
	}
	defer release()
	data, existed, doc, err := readConfigDocument(path, "ollama_num_ctx")
	if err != nil {
		return err
	}
	keys := []string{"ollama_num_ctx", "continuity_num_ctx_ceil"}
	for _, key := range keys {
		data, err = patchConfigSource(data, doc, []string{key}, tokens)
		if err != nil {
			return writeOrShapeFailed(key, "updating conversation memory", err)
		}
		if _, err = verifyPatched(data, []string{key}, tokens); err != nil {
			return writeFailed(key, "verifying conversation memory", err)
		}
		doc, err = migrationYAMLDocument(data)
		if err != nil {
			return writeFailed(key, "parsing conversation memory", err)
		}
	}
	if _, err := backupAndReplace(path, data, existed, "ollama_num_ctx"); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	for _, key := range keys {
		v.Set(key, tokens)
	}
	return nil
}
