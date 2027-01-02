package brain

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, `AppData\Roaming`))
	root := filepath.Join(home, "work")
	other := filepath.Join(home, "other")
	for _, dir := range []string{root, other, filepath.Join(root, "sub")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "junction"), other).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	b := NewBoundary(root)
	drive := filepath.VolumeName(home)
	rooted := other[len(drive):]

	for _, path := range []string{"sub", `sub\new.txt`, "sub/new.txt", filepath.Join(root, "x"), `sub\..\x`} {
		if err := b.CheckPath(root, path); err != nil {
			t.Errorf("inside path refused: %v", err)
		}
	}
	for _, path := range []string{other, `..\other`, "../other", `sub\..\..\other`, `junction\x`, `C:\Windows\win.ini`, rooted, `\\localhost\C$\x`} {
		if b.CheckPath(root, path) == nil {
			t.Errorf("path %s allowed", path)
		}
	}
	for _, command := range []string{
		"Get-ChildItem sub", `type sub\new.txt`, `Get-Content C:\Windows\win.ini`, "cmd /c dir /b", "git status",
	} {
		if err := b.CheckCommand(root, command); err != nil {
			t.Errorf("%s refused: %v", command, err)
		}
	}
	for _, command := range []string{
		"Get-ChildItem " + other, `dir ..\other`, "ls ~", `ls ~\other`, `ls $HOME\other`, `ls $home/other`,
		`ls $env:USERPROFILE\other`, `ls ${env:userprofile}\other`, `cmd /c dir %USERPROFILE%\other`,
		`ls $env:APPDATA`, `ls junction`, "ls " + rooted, `ls "` + other + `"`, `ls \\localhost\C$\Users`,
		drive + `..\other`,
	} {
		if b.CheckCommand(root, command) == nil {
			t.Errorf("command %s allowed", command)
		}
	}
}

func TestWindowsBoundaryClosesThePrivateFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, `AppData\Roaming`))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, `AppData\Local`))
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	b := openBoundary()
	for _, path := range []string{filepath.Join(home, `.ssh\id_ed25519`), `..\.SSH\id_ed25519`, filepath.Join(home, `AppData\Local\Google\Chrome\User Data\Default`)} {
		if b.CheckPath(work, path) == nil {
			t.Errorf("path %s allowed", path)
		}
	}
	for _, command := range []string{
		`type ~\.ssh\id_ed25519`, `Get-Content "$HOME\.ssh\id_ed25519"`, `type %USERPROFILE%\.aws\credentials`,
		`Get-Content "$env:APPDATA\GitHub CLI\hosts.yml"`, `dir "$env:LOCALAPPDATA\Google\Chrome\User Data"`,
		`cmd /c "type ` + filepath.Join(home, `.ssh\id_ed25519`) + `"`,
	} {
		if b.CheckCommand(work, command) == nil {
			t.Errorf("command %s allowed", command)
		}
	}
	for _, command := range []string{`dir ..\other`, `type "$HOME\My Documents\a.txt"`, `dir $env:APPDATA`, "camp list"} {
		if err := b.CheckCommand(work, command); err != nil {
			t.Errorf("%s refused: %v", command, err)
		}
	}
}
