package brain

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// privatePath is a place closed to every worker: below base, or below home
// when base is empty. A "*" in a step matches as path.Match does, and except
// names one folder inside it that stays open.
type privatePath struct {
	base   string
	steps  string
	except string
}

// privateUnderHome holds keys, passwords and saved conversations. The folders
// themselves stay open where they also hold settings or skills.
var privateUnderHome = []string{
	".ssh", ".gnupg", ".password-store", ".aws", ".azure", ".kube", ".docker/config.json",
	".netrc", "_netrc", ".git-credentials", ".npmrc", ".pypirc",
	".cargo/credentials", ".cargo/credentials.toml",
	".config/gh", ".config/gcloud", ".config/op", ".config/git/credentials", ".local/share/keyrings",

	"Library/Keychains", "Library/Cookies", "Library/Group Containers/*.com.1password",
	"Library/Application Support/Google/Chrome", "Library/Application Support/Chromium",
	"Library/Application Support/BraveSoftware", "Library/Application Support/Microsoft Edge",
	"Library/Application Support/Arc", "Library/Application Support/Firefox",
	".mozilla", ".config/google-chrome", ".config/chromium", ".config/BraveSoftware", ".config/microsoft-edge",

	"AppData/Local/Google/Chrome/User Data", "AppData/Local/Microsoft/Edge/User Data",
	"AppData/Local/BraveSoftware", "AppData/Roaming/Mozilla/Firefox", "AppData/Roaming/gnupg",
	"AppData/*/Microsoft/Credentials", "AppData/*/Microsoft/Vault", "AppData/Roaming/Microsoft/Protect",
	"AppData/Roaming/GitHub CLI", "AppData/Roaming/gcloud",

	".claude.json*", ".claude/.credentials.json", ".claude/projects", ".claude/sessions",
	".claude/history.jsonl", ".claude/file-history", ".claude/paste-cache",
	".codex/auth.json", ".codex/sessions", ".codex/archived_sessions", ".codex/history.jsonl",
	".grok/auth.json", ".grok/sessions", ".grok/active_sessions.json",
	".cursor/auth.json", ".cursor/chats", ".cursor/acp-sessions", ".cursor/projects",
	".gemini/oauth_creds.json", ".gemini/google_accounts.json", ".gemini/history", ".gemini/tmp",
	".pi/agent/auth.json", ".pi/agent/sessions",

	".obey/.env", ".obey/keys", ".obey/ssh-ctl", ".obey/daemon", ".obey/daemon.yaml*", ".obey/machines.yaml*",
}

// privateInInstall is the same for the folder of an Obey Voice install.
// Pictures and sounds sent in a conversation are in sessions/attachments, and
// a job is given them by path.
var privateInInstall = []privatePath{
	{steps: "config.yaml*"}, {steps: "sessions", except: "attachments"},
	{steps: "captures"}, {steps: "debug"}, {steps: "logs"}, {steps: "host"}, {steps: "serve"},
}

func privatePaths() []privatePath {
	all := make([]privatePath, 0, len(privateUnderHome)+2*len(privateInInstall))
	for _, steps := range privateUnderHome {
		all = append(all, privatePath{steps: steps})
	}
	for _, p := range privateInInstall {
		all = append(all,
			privatePath{base: config.ConfigDir(), steps: p.steps, except: p.except},
			privatePath{steps: ".obey/agents/voice/*/" + p.steps, except: p.except})
	}
	return all
}

// private reports whether an absolute path is in a private place, as written
// or where it really lands. A worker that was started inside one may use it.
func (b Boundary) private(workDir, abs string) bool {
	if len(b.closed) == 0 {
		return false
	}
	candidates := []string{filepath.Clean(abs)}
	if real, ok := resolve(abs); ok && real != candidates[0] {
		candidates = append(candidates, real)
	}
	for _, p := range b.closed {
		for _, candidate := range candidates {
			if b.holds(p, candidate) && !b.holds(p, filepath.Clean(workDir)) {
				return true
			}
		}
	}
	return false
}

func (b Boundary) holds(p privatePath, abs string) bool {
	base := p.base
	if base == "" {
		base = b.home
	}
	if base == "" {
		return false
	}
	bases := []string{base}
	if real, ok := resolve(base); ok && real != base {
		bases = append(bases, real)
	}
	want := strings.Split(p.steps, "/")
	for _, base := range bases {
		rest, ok := stepsBelow(abs, base)
		if !ok || len(rest) < len(want) || !matchSteps(want, rest) {
			continue
		}
		if p.except != "" && len(rest) > len(want) && strings.EqualFold(rest[len(want)], p.except) {
			continue
		}
		return true
	}
	return false
}

// stepsBelow is the steps from base to abs. Letter case is ignored: on macOS
// and Windows ~/.SSH is ~/.ssh.
func stepsBelow(abs, base string) ([]string, bool) {
	from, to := splitPath(filepath.Clean(base)), splitPath(filepath.Clean(abs))
	if len(to) <= len(from) {
		return nil, false
	}
	for i, step := range from {
		if !strings.EqualFold(step, to[i]) {
			return nil, false
		}
	}
	return to[len(from):], true
}

func matchSteps(want, got []string) bool {
	for i, step := range want {
		if ok, err := path.Match(strings.ToLower(step), strings.ToLower(got[i])); err != nil || !ok {
			return false
		}
	}
	return true
}
