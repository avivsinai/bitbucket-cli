package pr

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
)

func TestCommentAttachments(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first, second, bad := filepath.Join(dir, "a,b.png"), filepath.Join(dir, "[b].png"), filepath.Join(dir, "invalid.png")
	for path, content := range map[string][]byte{first: data.Bytes(), second: data.Bytes(), bad: []byte("plain text")} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		flags   []string
		failAt  int
		wantErr string
	}{
		{"inline", []string{"--file", "main.go", "--to-line", "7"}, 0, ""},
		{"reply", []string{"--parent", "23"}, 0, ""},
		{"draft", []string{"--pending"}, 0, "--pending"},
		{"bad template", []string{"--template", "{{"}, 0, "parse template"},
		{"dc", nil, 0, "Cloud"},
		{"invalid last image", []string{"--attach", bad}, 0, "invalid.png"},
		{"upload failure", nil, 2, "already uploaded"},
		{"comment failure", nil, 3, "already uploaded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var urls []string
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == tc.failAt {
					http.Error(w, "denied", http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/repositories/ws/repo/downloads":
					file, h, err := r.FormFile("files")
					if err != nil {
						t.Error(err)
						return
					}
					defer func() { _ = file.Close() }()
					got, err := io.ReadAll(file)
					if err != nil || !bytes.Equal(got, data.Bytes()) {
						t.Error("incorrect uploaded bytes")
					}
					urls = append(urls, "https://bitbucket.org/ws/repo/downloads/"+h.Filename)
				case "/repositories/ws/repo/pullrequests/42/comments":
					var body struct {
						Content struct{ Raw string }
						Inline  struct {
							Path string
							To   int
						}
						Parent struct{ ID int }
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if len(urls) != 2 || urls[0] == urls[1] || body.Content.Raw != "Review\n\n![a,b.png]("+urls[0]+")\n\n![\\[b\\].png]("+urls[1]+")" {
						t.Errorf("unexpected comment %q", body.Content.Raw)
					}
					if tc.name == "inline" && (body.Inline.Path != "main.go" || body.Inline.To != 7) {
						t.Error("lost diff anchor")
					}
					if tc.name == "reply" && body.Parent.ID != 23 {
						t.Error("lost parent")
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				w.WriteHeader(http.StatusCreated)
			}))
			kind := "cloud"
			if tc.name == "dc" {
				kind = "dc"
			}
			cfg := &config.Config{ActiveContext: "default", Contexts: map[string]*config.Context{"default": {Host: "main", Workspace: "ws", DefaultRepo: "repo"}}, Hosts: map[string]*config.Host{"main": {Kind: kind, BaseURL: server.URL, Username: "u", Token: "t"}}}
			var stdout, stderr strings.Builder
			cmd := newCommentCmd(newReviewerTestFactory(cfg, &stdout, &stderr))
			cmd.PersistentFlags().Bool("json", false, "")
			cmd.PersistentFlags().String("template", "", "")
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs(append([]string{"42", "--text", "Review", "--json", "--attach", first, "--attach", second}, tc.flags...))
			err := cmd.Execute()
			server.Close()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || calls != tc.failAt {
					t.Fatalf("calls %d, err %v", calls, err)
				}
				for _, u := range urls {
					if !strings.Contains(err.Error(), u) {
						t.Errorf("missing uploaded URL %s", u)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result struct{ Attachments []struct{ Name, URL string } }
			if err := json.Unmarshal([]byte(stdout.String()), &result); err != nil || calls != 3 || len(result.Attachments) != 2 {
				t.Fatalf("calls %d, output %s", calls, stdout.String())
			}
			for i, a := range result.Attachments {
				if a.URL != urls[i] || a.Name == "" {
					t.Errorf("unexpected metadata %+v", a)
				}
			}
		})
	}
}
