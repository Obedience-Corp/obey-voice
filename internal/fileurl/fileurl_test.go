package fileurl

import (
	"net/url"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a b#c%.db")
	u := FromPath(path)
	parsed, err := url.Parse(u.String())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "" || Path(parsed) != path {
		t.Fatalf("%s became host %q path %q", u.String(), parsed.Host, Path(parsed))
	}
}

func TestDrivePaths(t *testing.T) {
	if u := fromSlash("C:/Users/x y"); u.String() != "file:///C:/Users/x%20y" {
		t.Fatal(u.String())
	}
	if got := toSlash("/C:/Users/x", "windows"); got != "C:/Users/x" {
		t.Fatal(got)
	}
	if got := toSlash("/C:/odd", "linux"); got != "/C:/odd" {
		t.Fatal(got)
	}
}
