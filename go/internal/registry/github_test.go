package registry

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The GitHub tree is what `skills update` compares against: a refusal, a junk
// answer or a huge one is "unavailable", so the caller falls back to Git.
func TestGitHubTree(t *testing.T) {
	var path, auth string
	status, body := 200, `{"sha":"root","tree":[{"path":"a","type":"blob","sha":"1"},{"path":"a","type":"tree","sha":"2"}]}`
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.RequestURI(), r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}, "")
	t.Setenv("GITHUB_API_URL", c.BaseURL+"/")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "second")

	tree, err := c.GitHubTree(context.Background(), "o", "r")
	if err != nil || path != "/repos/o/r/git/trees/HEAD?recursive=1" || auth != "Bearer second" {
		t.Fatalf("%v %q %q", err, path, auth)
	}
	for folder, want := range map[string]string{"": "root", "a": "2", "b": ""} {
		if sha, found := tree.FolderSHA(folder); sha != want || found != (want != "") {
			t.Errorf("folder %q: %q %v", folder, sha, found)
		}
	}
	if _, found := (&Tree{}).FolderSHA(""); found {
		t.Error("a tree without an id has no root")
	}
	t.Setenv("GITHUB_TOKEN", "first")
	if _, _ = c.GitHubTree(context.Background(), "o", "r"); auth != "Bearer first" {
		t.Errorf("auth %q", auth)
	}

	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"rate limit": {403, `{}`},
		"junk":       {200, `<html>`},
		"too large":  {200, strings.Repeat(" ", maxBody+2)},
	} {
		status, body = answer.status, answer.body
		if _, err := c.GitHubTree(context.Background(), "o", "r"); kindOf(err) != KindUnavailable {
			t.Errorf("%s: %v", name, err)
		}
	}
	path = ""
	for _, bad := range [][2]string{{"o/x", "r"}, {"o", "r?x"}, {"", "r"}} {
		if _, err := c.GitHubTree(context.Background(), bad[0], bad[1]); kindOf(err) != KindUsage || path != "" {
			t.Errorf("%v: %v %q", bad, err, path)
		}
	}
	t.Setenv("GITHUB_API_URL", "http://127.0.0.1:1")
	if _, err := c.GitHubTree(context.Background(), "o", "r"); kindOf(err) != KindUnavailable {
		t.Errorf("offline: %v", err)
	}
}

// A name that would leave the download path is refused before the network.
func TestDownloadRefusesPathSegments(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("asked the network") }, "")
	for _, bad := range [][3]string{{"..", "r", "s"}, {"o", ".", "s"}, {"o", "r", "a/b"}, {"o", "r", ""}} {
		if _, err := c.Download(context.Background(), bad[0], bad[1], bad[2]); kindOf(err) != KindUsage {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
