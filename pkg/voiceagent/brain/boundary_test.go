package brain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// fence is a boundary at home/campaigns/demo with a fake home, so the
// tests never depend on the real one.
func fence(t *testing.T) (Boundary, string) {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, "campaigns", "demo")
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Boundary{Root: root, home: home}, home
}

func TestBoundaryPathsStayUnderTheRoot(t *testing.T) {
	b, home := fence(t)
	work := filepath.Join(b.Root, "notes")
	ok := []string{".", "README.md", "notes/todo.md", b.Root, filepath.Join(b.Root, "a", "b.txt"), "../README.md"}
	for _, p := range ok {
		if err := b.CheckPath(work, p); err != nil {
			t.Errorf("CheckPath(%q) = %v, want inside", p, err)
		}
	}
	refused := []string{"../../other/x", "/etc/hosts", filepath.Join(home, ".grok", "sessions"), filepath.Join(home, "campaigns", "other", "README.md"), "../.."}
	for _, p := range refused {
		err := b.CheckPath(work, p)
		if err == nil || !strings.Contains(err.Error(), "Keep jobs in the project folder") {
			t.Errorf("CheckPath(%q) = %v, want refused", p, err)
		}
	}
}

func TestBoundaryCommandsRefuseHomeOutsideTheRootAndTheRegistry(t *testing.T) {
	b, home := fence(t)
	other := filepath.Join(home, "campaigns", "other")
	ok := []string{
		"ls",
		"ls /usr/bin",
		"go build ./...",
		"git commit -m 'notes'",
		"git -C notes log",
		"echo a > notes/../out.txt",
		"cat /etc/hosts | head",
		"camp status",
		"/opt/homebrew/bin/go version",
	}
	for _, c := range ok {
		if err := b.CheckCommand(b.Root, c); err != nil {
			t.Errorf("CheckCommand(%q) = %v, want allowed", c, err)
		}
	}
	refused := []string{
		"cat ~/.grok/sessions/x/chat_history.jsonl",
		"ls ~",
		"cat $HOME/.claude/projects/x",
		"cat ${HOME}/.obey/campaign/registry.json",
		"cd " + other + " && git commit -m x",
		"git -C ../other status",
		"git -C=" + other + " log",
		"GIT_DIR=" + other + "/.git git log",
		"camp list --json",
		"/opt/homebrew/bin/camp list",
		"cd .. && ls",
	}
	for _, c := range refused {
		if err := b.CheckCommand(b.Root, c); err == nil {
			t.Errorf("CheckCommand(%q) = nil, want refused", c)
		}
	}
}

func TestBoundaryOffChecksNothing(t *testing.T) {
	var b Boundary
	if b.Enabled() || b.CheckPath("/x", "/etc/hosts") != nil || b.CheckCommand("/x", "camp list") != nil {
		t.Fatal("an empty boundary must not refuse anything")
	}
	if NewBoundary("  ").Enabled() {
		t.Fatal("blank root must be no boundary")
	}
}

func TestBoundaryFollowsASymlinkedRoot(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "real-campaign")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "campaign-link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.WriteFile(filepath.Join(real, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := Boundary{Root: link, home: home}
	if err := b.CheckPath(link, filepath.Join(real, "a.txt")); err != nil {
		t.Fatalf("real path under a symlinked root refused: %v", err)
	}
}

// The prompt names the root and never mentions campaigns unless the root
// is one: a user without festival is not told about a thing they lack.
func TestBoundaryContextNamesTheRootAndMentionsCampaignsOnlyWhenThereIsOne(t *testing.T) {
	plain := t.TempDir()
	got := BoundaryContext(plain, plain)
	for _, want := range []string{"Boundary:", "stays under " + plain, "git commit or git push outside " + plain, "saved conversations"} {
		if !strings.Contains(got, want) {
			t.Errorf("boundary context lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "your campaign") || strings.Contains(got, "other campaigns") || strings.Contains(got, "camp list") {
		t.Errorf("a plain directory's boundary talks about campaigns:\n%s", got)
	}

	camp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(camp, ".campaign"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(camp, ".campaign", "campaign.yaml"), []byte("name: demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = BoundaryContext(camp, camp)
	if !strings.Contains(got, "your campaign") || !strings.Contains(got, "camp list") {
		t.Errorf("a campaign root's boundary should name the campaign and camp list:\n%s", got)
	}
}

// Links are judged where they land, in every shape the reviews found: an
// escaping target, a dangling target, a link followed by "..", and a cycle.
func TestBoundaryResolvesLinksLikeTheKernel(t *testing.T) {
	b, home := fence(t)
	other := filepath.Join(home, "other")
	if err := os.MkdirAll(filepath.Join(other, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustLink := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(b.Root, name)); err != nil {
			t.Skipf("symlink: %v", err)
		}
	}
	mustLink(filepath.Join(other, "sub"), "linked")
	mustLink(filepath.Join(home, "new-outside-file"), "dangling")
	mustLink(filepath.Join(b.Root, "notes", "new.md"), "inner")
	mustLink("loop", "loop")
	mustLink("../other", "rel")

	refused := []string{
		"dangling",
		filepath.Join(b.Root, "dangling"),
		b.Root + "/linked/../secret",
		b.Root + "/linked/../newfile",
		"loop",
		"rel/secret",
		b.Root + "/rel/../../.grok",
	}
	for _, p := range refused {
		if err := b.CheckPath(b.Root, p); err == nil {
			t.Errorf("CheckPath(%q) = nil, want refused", p)
		}
	}
	allowed := []string{"inner", b.Root + "/notes/../README.md", filepath.Join(b.Root, "inner")}
	for _, p := range allowed {
		if err := b.CheckPath(b.Root, p); err != nil {
			t.Errorf("CheckPath(%q) = %v, want allowed", p, err)
		}
	}
	for _, c := range []string{"cat linked/../secret", "touch dangling", "ls rel/../../.grok"} {
		if err := b.CheckCommand(b.Root, c); err == nil {
			t.Errorf("CheckCommand(%q) = nil, want refused", c)
		}
	}
}

func TestWorkerDeniedToolsOnlyForAFencedWorker(t *testing.T) {
	if got := workerDeniedTools(nil); got != nil {
		t.Fatalf("nil cfg = %v, want nil", got)
	}
	if got := workerDeniedTools(&config.Config{}); got != nil {
		t.Fatalf("live brain = %v, want nil", got)
	}
	got := workerDeniedTools(&config.Config{WorkerBoundary: "/camp"})
	if len(got) == 0 || !strings.Contains(strings.Join(got, " "), "camp list") {
		t.Fatalf("fenced worker = %v, want camp list denied", got)
	}
}

// A symlink under the root is judged by where it points: out is out, for a
// file that exists and for one that would be created, on the file tools and
// in a shell command. A link that stays inside is still fine.
func TestBoundaryRefusesASymlinkThatLeavesTheRoot(t *testing.T) {
	b, home := fence(t)
	other := filepath.Join(home, "campaigns", "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(b.Root, "linked")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(b.Root, "notes"), filepath.Join(b.Root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"linked/secret", "linked/new-file", "linked/deeper/new-file", "linked", filepath.Join(b.Root, "linked", "secret")} {
		if err := b.CheckPath(b.Root, p); err == nil {
			t.Errorf("CheckPath(%q) = nil, want refused: it resolves outside the root", p)
		}
	}
	if err := b.CheckPath(b.Root, "alias/todo.md"); err != nil {
		t.Errorf("a link that stays inside was refused: %v", err)
	}
	for _, c := range []string{"cat linked/secret", "cp notes/a linked/b", "ls " + filepath.Join(b.Root, "linked")} {
		if err := b.CheckCommand(b.Root, c); err == nil {
			t.Errorf("CheckCommand(%q) = nil, want refused", c)
		}
	}
	if err := b.CheckCommand(b.Root, "cat alias/todo.md"); err != nil {
		t.Errorf("a link that stays inside was refused in a command: %v", err)
	}

	// A link outside home that leads into home is home.
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".grok", "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".grok"), filepath.Join(elsewhere, "link")); err != nil {
		t.Fatal(err)
	}
	if err := b.CheckCommand(b.Root, "ls "+filepath.Join(elsewhere, "link", "sessions")); err == nil {
		t.Error("a link from outside home into ~/.grok was allowed")
	}
	if err := b.CheckCommand(b.Root, "ls "+elsewhere); err != nil {
		t.Errorf("a plain directory outside home was refused: %v", err)
	}
}

// openFence is what a worker has with voice_worker_boundary off.
func openFence(t *testing.T) (Boundary, string, string) {
	t.Helper()
	home := t.TempDir()
	work := filepath.Join(home, "campaigns", "demo")
	for _, dir := range []string{work, filepath.Join(home, ".ssh"), filepath.Join(home, ".claude", "projects")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Boundary{home: home, closed: privatePaths()}, home, work
}

func TestAnOpenWorkerGoesAnywhereButThePrivateFolders(t *testing.T) {
	b, home, work := openFence(t)
	install := ".obey/agents/voice/obey-voice/"
	open := []string{
		"Library/Application Support/Some App/data.json", "campaigns/other/README.md", ".claude/settings.json",
		".claude/skills/x/SKILL.md", ".config/nvim/init.lua", ".sshconfig-notes",
		install + "sessions/attachments/a.png", install + "skills/x/SKILL.md", install + "meetings/a.md",
	}
	for _, p := range open {
		for _, path := range []string{filepath.Join(home, p), "~/" + p} {
			if strings.HasPrefix(path, "/") {
				if err := b.CheckPath(work, path); err != nil {
					t.Errorf("CheckPath(%q) = %v, want allowed", path, err)
				}
			}
			if err := b.CheckCommand(work, `cat "`+path+`"`); err != nil {
				t.Errorf("cat %q = %v, want allowed", path, err)
			}
		}
	}
	closed := []string{
		".ssh/id_ed25519", ".SSH/id_ed25519", ".ssh", ".aws/credentials", ".claude/projects/x/y.jsonl", ".claude.json",
		".codex/auth.json", ".grok/sessions/x", "Library/Keychains/login.keychain-db", ".obey/.env",
		"Library/Application Support/Google/Chrome/Default/Login Data",
		install + "config.yaml", install + "config.yaml.bak.1", install + "sessions/x.json", ".obey/agents/voice/nora/host/devices.json",
	}
	for _, p := range closed {
		path := filepath.Join(home, p)
		if err := b.CheckPath(work, path); err == nil || !strings.Contains(err.Error(), "is private") {
			t.Errorf("CheckPath(%q) = %v, want private", path, err)
		}
		for _, c := range []string{`cat "` + path + `"`, `cat "$HOME/` + p + `"`, "cat " + strings.ReplaceAll("~/"+p, " ", `\ `)} {
			if err := b.CheckCommand(work, c); err == nil || !strings.Contains(err.Error(), "is private") {
				t.Errorf("%s = %v, want private", c, err)
			}
		}
	}
	for _, c := range []string{
		"cd ~ && cat .ssh/id_ed25519", "cat ../../.ssh/id_ed25519", `sh -c "cat ~/.ssh/id_ed25519"`, `sh -c "/bin/cat ~/.ssh/id_ed25519"`,
		`cat "$HOME"/.ssh/id_ed25519`, `cat ~/.s\sh/id_ed25519`, "cp ~/.ssh/id_ed25519 /tmp/x", "GIT_SSH_KEY=~/.ssh/id_ed25519 git fetch",
	} {
		if err := b.CheckCommand(work, c); err == nil {
			t.Errorf("CheckCommand(%q) = nil, want refused", c)
		}
	}
	for _, c := range []string{"ls ~", "camp list", "cd ../other && git status", `git commit -m "ignore .ssh and .npmrc"`, "echo .ssh >> .gitignore"} {
		if err := b.CheckCommand(work, c); err != nil {
			t.Errorf("CheckCommand(%q) = %v, want allowed", c, err)
		}
	}
}

func TestPrivateFoldersAreJudgedWhereALinkLands(t *testing.T) {
	b, home, work := openFence(t)
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(work, "keys")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := b.CheckPath(work, "keys/id_ed25519"); err == nil {
		t.Error("a link into ~/.ssh was opened")
	}
	if err := b.CheckCommand(work, "cat keys/id_ed25519"); err == nil {
		t.Error("a command read through a link into ~/.ssh")
	}
}

// A job started in a private folder was sent there by the user.
func TestAWorkerStartedInAPrivateFolderMayUseIt(t *testing.T) {
	b, home, _ := openFence(t)
	ssh := filepath.Join(home, ".ssh")
	if err := b.CheckPath(ssh, "config"); err != nil {
		t.Errorf("its own folder was refused: %v", err)
	}
	if err := b.CheckPath(ssh, filepath.Join(home, ".aws", "credentials")); err == nil {
		t.Error("another private folder was opened")
	}
}

func TestAWorkerKeptInHomeHasNoPrivateFolders(t *testing.T) {
	b, home, _ := openFence(t)
	b.Root = home
	if err := b.CheckPath(home, ".ssh/id_ed25519"); err == nil || !strings.Contains(err.Error(), "is private") {
		t.Errorf("CheckPath = %v, want private", err)
	}
	if err := b.CheckPath(home, "notes.md"); err != nil {
		t.Errorf("CheckPath = %v, want allowed", err)
	}
}

func TestARefusalNamesTheWholePathAndTheSetting(t *testing.T) {
	b, home := fence(t)
	for _, c := range []string{`ls ~/Library/Application\ Support/App`, `ls "$HOME/Library/Application Support/App"`, `ls '` + home + `/Library/Application Support/App'`} {
		err := b.CheckCommand(b.Root, c)
		if err == nil || !strings.Contains(err.Error(), "Library/Application Support/App is outside") || !strings.Contains(err.Error(), config.WorkerBoundaryTitle) {
			t.Errorf("%s = %v", c, err)
		}
	}
}

func TestAQuotedPathWithSpacesInsideTheRootIsAllowed(t *testing.T) {
	home := t.TempDir()
	b := Boundary{Root: filepath.Join(home, "My Work"), home: home}
	if err := os.MkdirAll(b.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{`cat "` + b.Root + `/a b.txt"`, `cat ~/My\ Work/a\ b.txt`, `grep -r x '` + b.Root + `'`} {
		if err := b.CheckCommand(b.Root, c); err != nil {
			t.Errorf("%s = %v, want allowed", c, err)
		}
	}
}

func TestBoundaryOfFollowsTheWorker(t *testing.T) {
	if boundaryOf(&config.Config{}).Enabled() || boundaryOf(nil).Enabled() {
		t.Error("the live brain has a boundary")
	}
	if b := boundaryOf(&config.Config{IsWorker: true}); !b.Enabled() || b.Root != "" {
		t.Errorf("open worker = %+v", b)
	}
	root := t.TempDir()
	if b := boundaryOf(&config.Config{IsWorker: true, WorkerBoundary: root}); b.Root != root || len(b.closed) == 0 {
		t.Errorf("kept worker = %+v", b)
	}
}

func TestAnOpenWorkersPromptSaysItMayLeave(t *testing.T) {
	got := BoundaryContext("", "/work")
	for _, want := range []string{"anywhere the user can", "Private folders are closed", "outside /work unless the task asks"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "stays under") {
		t.Errorf("an open worker is told to stay:\n%s", got)
	}
}
