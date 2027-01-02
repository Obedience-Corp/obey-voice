package brain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Boundary is what a worker may open. Every worker is kept out of the private
// folders: keys, passwords and saved conversations. With voice_worker_boundary
// on it also stays under Root, the directory it was launched in, or that
// directory's campaign root when it sits inside one.
//
// On 2026-09-06 a worker listed a CLI's session store under home, read another
// thread, and committed to a repository in a different campaign. The boundary
// is a fence on the tools Obey Voice runs itself (the Ollama worker) and a rule
// in the prompt for the tools a CLI runs on its own.
type Boundary struct {
	Root string
	home string
	// closed are the private places, each a pattern under home or an absolute
	// path.
	closed []privatePath
}

// NewBoundary fences root and closes the private folders. An empty root is no
// boundary at all.
func NewBoundary(root string) Boundary {
	root = strings.TrimSpace(root)
	if root == "" {
		return Boundary{}
	}
	b := openBoundary()
	b.Root = filepath.Clean(root)
	return b
}

// openBoundary closes the private folders and nothing else.
func openBoundary() Boundary {
	home, _ := os.UserHomeDir()
	return Boundary{home: filepath.Clean(home), closed: privatePaths()}
}

// boundaryOf is the boundary cfg's tools run in: none on the live brain.
func boundaryOf(cfg *config.Config) Boundary {
	if root := workerBoundary(cfg); root != "" {
		return NewBoundary(root)
	}
	if cfg != nil && cfg.IsWorker {
		return openBoundary()
	}
	return Boundary{}
}

// Enabled reports whether there is anything to check.
func (b Boundary) Enabled() bool { return b.Root != "" || len(b.closed) > 0 }

// check applies the boundary to one tool call before it runs.
func (b Boundary) check(workDir string, call api.ToolCall) error {
	if !b.Enabled() {
		return nil
	}
	args := call.Function.Arguments.ToMap()
	switch call.Function.Name {
	case "list_files":
		path, _ := args["path"].(string)
		if path == "" {
			path = "."
		}
		return b.CheckPath(workDir, path)
	case "read_file", "write_file", viewImageToolName, playAudioToolName:
		path, _ := args["path"].(string)
		return b.CheckPath(workDir, path)
	case "run_command":
		command, _ := args["command"].(string)
		return b.CheckCommand(workDir, command)
	}
	return nil
}

// CheckPath refuses a file-tool path that is private or outside the boundary.
// It judges the exact string the tool will open (resolvePath), walked the way the kernel
// walks it, so the guard and the operation cannot disagree. File tools have
// no reason to leave the boundary: a worker that needs /etc has the shell.
func (b Boundary) CheckPath(workDir, path string) error {
	if !b.Enabled() || strings.TrimSpace(path) == "" {
		return nil
	}
	opened := resolvePath(workDir, path)
	if b.private(workDir, opened) {
		return refusePrivate(path)
	}
	if b.Root == "" || b.inside(opened) {
		return nil
	}
	return b.refuse(path)
}

// CheckCommand refuses a shell command that names a place a worker has no
// business in: a private folder and, when there is a root, a path under the
// home directory but outside it, a relative path that climbs or links out, or
// the campaign registry. The rest of the filesystem (/usr, /opt, /tmp) stays
// open.
//
// This reads the command's words; it is a fence, not a sandbox. A command
// that hides a path from it still runs with the working directory as cwd.
func (b Boundary) CheckCommand(workDir, command string) error {
	if !b.Enabled() {
		return nil
	}
	words := commandWords(command)
	// from is where a cd in the command has gone, which is where the names
	// after it are.
	from := ""
	for i, word := range words {
		if b.Root != "" && filepath.Base(word.text) == "camp" && i+1 < len(words) && words[i+1].text == "list" {
			return fmt.Errorf("camp list is not available to this job; work under %s", b.Root)
		}
		path := onDrive(workDir, b.expandHome(word.text))
		if filepath.IsAbs(path) {
			if i > 0 && (words[i-1].text == "cd" || words[i-1].text == "pushd") {
				from = path
			}
		} else if from != "" && b.private(workDir, joinRaw(from, path)) {
			return refusePrivate(word.text)
		}
		if err := b.checkWord(workDir, word, path); err != nil {
			return err
		}
	}
	return nil
}

// checkWord judges one word of a command, whose path is the word with home
// written out.
func (b Boundary) checkWord(workDir string, word commandWord, path string) error {
	absolute := filepath.IsAbs(path)
	if !absolute {
		// A plain word is a path only if its first segment is one under the
		// working directory: a symlink there that points out must not be a
		// shorter way to say ~/.grok, for a file that exists or one the
		// command would create.
		if !climbs(path) && !b.firstSegmentExists(workDir, path) {
			return nil
		}
		path = joinRaw(workDir, path)
	}
	if b.private(workDir, path) {
		return refusePrivate(word.text)
	}
	if b.Root == "" || word.partial {
		return nil
	}
	if (absolute && b.leavesHome(path)) || (!absolute && !b.inside(path)) {
		return b.refuse(word.text)
	}
	return nil
}

// leavesHome reports an absolute path that lands under the home directory
// but outside the boundary, judged where it really points: a link under
// /tmp into ~/.grok is ~/.grok.
func (b Boundary) leavesHome(abs string) bool {
	if b.inside(abs) {
		return false
	}
	if networkPath(abs) {
		return true
	}
	real, ok := resolve(abs)
	if !ok {
		return true
	}
	return b.underHome(abs) || b.underHome(real)
}

func (b Boundary) refuse(path string) error {
	return fmt.Errorf("%s is outside %s, and this job is kept in that folder. The user can change that with %q, in Settings or for one persona", path, b.Root, config.WorkerBoundaryTitle)
}

func refusePrivate(path string) error {
	return fmt.Errorf("%s is private: keys, passwords and saved conversations are closed to background jobs", path)
}

func (b Boundary) expandHome(tok string) string {
	if b.home == "" {
		return tok
	}
	switch {
	case tok == "~":
		return b.home
	case strings.HasPrefix(filepath.ToSlash(tok), "~/"):
		return b.home + tok[1:]
	}
	for _, name := range homeVariables {
		if len(tok) >= len(name) && sameVariable(tok[:len(name)], name) {
			return b.home + tok[len(name):]
		}
	}
	return expandAppData(tok)
}

func (b Boundary) firstSegmentExists(workDir, rel string) bool {
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	if first == "" || first == "." {
		return false
	}
	_, err := os.Lstat(filepath.Join(workDir, first))
	return err == nil
}

// joinRaw attaches a relative path to the working directory without cleaning
// it: "linked/.." must reach resolve with the link still in front of the "..".
func joinRaw(workDir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return workDir + string(filepath.Separator) + path
}

// inside judges a path by where it really lands, so a symlink under the root
// that leads out is out (dangling or not, with or without a ".." behind it),
// and a root reached through a symlink still owns its real files.
func (b Boundary) inside(p string) bool {
	real, ok := resolve(p)
	if !ok {
		return false
	}
	root, ok := resolve(b.Root)
	if !ok {
		root = b.Root
	}
	return isUnder(real, root)
}

// maxLinks bounds symlink traversal in resolve, as the kernel's does.
const maxLinks = 40

// resolve walks an absolute path the way the kernel opens it: each symlink
// is followed where it stands (a relative target against the link's own
// directory), ".." applies to the directory reached so far rather than to
// the text, and components that do not exist yet are kept as written, which
// is where a new file would land. A dangling link is followed to its target.
// It reports false on a link cycle or an unreadable link.
func resolve(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	cur, pending := splitRoot(path)
	links := 0
	for len(pending) > 0 {
		c := pending[0]
		pending = pending[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, c)
		fi, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{longPath(cur), c}, pending...)...), true
		}
		if !isLink(next, fi) {
			cur = next
			continue
		}
		links++
		if links > maxLinks {
			return "", false
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", false
		}
		steps := splitPath(target)
		if target = onDrive(cur, target); filepath.IsAbs(target) {
			cur, steps = splitRoot(target)
		}
		pending = append(steps, pending...)
	}
	return longPath(cur), true
}

// splitRoot separates the root of an absolute path from the steps below it.
func splitRoot(p string) (root string, steps []string) {
	volume := filepath.VolumeName(p)
	return filepath.FromSlash(volume) + string(filepath.Separator), splitPath(p[len(volume):])
}

func splitPath(p string) []string {
	return strings.Split(filepath.ToSlash(p), "/")
}

// underHome compares against home as given and as it really is, since a
// home directory can itself sit behind a symlink (/var on macOS).
func (b Boundary) underHome(abs string) bool {
	if b.home == "" {
		return false
	}
	if isUnder(abs, b.home) {
		return true
	}
	real, ok := resolve(b.home)
	return ok && isUnder(abs, real)
}

func isUnder(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func climbs(tok string) bool {
	tok = filepath.ToSlash(tok)
	return tok == ".." || strings.HasPrefix(tok, "../") || strings.Contains(tok, "/../") || strings.HasSuffix(tok, "/..")
}

// BoundaryContext is the prompt element every worker gets, whichever brain
// runs it. The Ollama worker also has the fence; a CLI worker has only this.
// An empty root is a worker that may go anywhere but the private folders.
// The campaign line appears only when the root is one; a user without
// campaigns is never told about them.
func BoundaryContext(root, workDir string) string {
	const private = "- Private folders are closed to you: keys and passwords (~/.ssh, keychains, browser profiles, credential files) and the saved conversations of any tool (such as those under ~/.claude, ~/.codex, ~/.grok and ~/.obey).\n"
	var b strings.Builder
	if root == "" {
		b.WriteString("\nBoundary:\n- You are a background worker. You can read, write and run things anywhere the user can, not only in the directory you start in. Use the folders the task is about.\n")
		b.WriteString(private)
		fmt.Fprintf(&b, "- Never run git commit or git push in a repository outside %s unless the task asks for it.\n", workDir)
		b.WriteString("- If something is refused, leave it, finish what you can, and say what was refused and why.")
		return b.String()
	}
	fmt.Fprintf(&b, "\nBoundary:\n- You are a background worker. Everything you read, write, or run stays under %s.\n", root)
	if config.CampaignFor(root).Found() {
		b.WriteString("- That directory is your campaign. Do not open other campaigns, and do not run camp list.\n")
	}
	b.WriteString("- Do not open other folders under the home directory.\n")
	b.WriteString(private)
	fmt.Fprintf(&b, "- Never run git commit or git push outside %s.\n", root)
	fmt.Fprintf(&b, "- If the task needs something past this boundary, leave it, finish what you can, and say what you could not do and that the user can turn off %q to allow it.", config.WorkerBoundaryTitle)
	return b.String()
}

// workerDeniedTools is the CLI-side half of the fence for a worker: the
// campaign registry stays out of reach, whether or not this root is a
// campaign (the rule is inert where camp is not installed). Nil for the
// live brain and for a worker whose boundary is off, so nothing changes there.
func workerDeniedTools(cfg *config.Config) []string {
	if cfg == nil || strings.TrimSpace(cfg.WorkerBoundary) == "" {
		return nil
	}
	return []string{"Bash(camp list)", "Bash(camp list:*)", "Bash(camp list *)"}
}
