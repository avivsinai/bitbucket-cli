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
		status  int
		wantErr string
	}{
		{"general", []string{"--json=false"}, 0, 0, ""},
		{"inline", []string{"--file", "main.go", "--to-line", "7"}, 0, 0, ""},
		{"reply", []string{"--parent", "23"}, 0, 0, ""},
		{"draft", []string{"--pending"}, 0, 0, "--pending"},
		{"bad template", []string{"--template", "{{"}, 0, 0, "parse template"},
		{"dc", nil, 0, 0, "Cloud"},
		{"blank text", []string{"--text", " "}, 0, 0, "non-empty"},
		{"directory", []string{"--attach", dir}, 0, 0, "regular file"},
		{"missing file", []string{"--attach", filepath.Join(dir, "missing.png")}, 0, 0, "missing.png"},
		{"invalid last image", []string{"--attach", bad}, 0, 0, "invalid.png"},
		{"upload rejected", nil, 2, 403, "rejected"},
		{"comment rejected", nil, 3, 403, "comment rejected"},
		{"first upload disconnected", nil, 1, 0, "outcome unknown"},
		{"second upload disconnected", nil, 2, 0, "outcome unknown"},
		{"gateway failure", nil, 2, 502, "outcome unknown"},
		{"comment disconnected", nil, 3, 0, "comment outcome unknown"},
		{"comment timeout", nil, 3, http.StatusRequestTimeout, "comment outcome unknown"},
		{"output failure", nil, 3, http.StatusCreated, "comment posted but writing output failed"},
		{"reply posted outside thread", []string{"--parent", "23"}, 3, 201, "comment created (id 99)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var urls []string
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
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
				if calls == tc.failAt {
					switch tc.status {
					case 0:
						// Drop the response after consuming the complete request.
						panic(http.ErrAbortHandler)
					case http.StatusCreated:
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, `{"id":99}`)
					default:
						http.Error(w, "failed", tc.status)
					}
					return
				}
				w.WriteHeader(http.StatusCreated)
			}))
			kind := "cloud"
			if tc.name == "dc" {
				kind = "dc"
			}
			cfg := &config.Config{
				ActiveContext: "default",
				Contexts: map[string]*config.Context{
					"default": {Host: "main", Workspace: "ws", DefaultRepo: "repo"},
				},
				Hosts: map[string]*config.Host{
					"main": {Kind: kind, BaseURL: server.URL, Username: "u", Token: "t"},
				},
			}
			var stdout, stderr strings.Builder
			factory := newReviewerTestFactory(cfg, &stdout, &stderr)
			if tc.name == "output failure" {
				factory.IOStreams.Out = failingWriter{}
			}
			cmd := newCommentCmd(factory)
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
				message, confirmed, listed := strings.Cut(err.Error(), "\nFiles already uploaded to Downloads:\n")
				unknown := strings.Contains(tc.wantErr, "outcome unknown")
				if strings.Contains(message, "outcome unknown") != unknown || (unknown && !strings.Contains(message, "before retrying")) {
					t.Errorf("incorrect retry guidance: %v", err)
				}
				if tc.failAt == 1 || tc.failAt == 2 {
					if len(urls) != tc.failAt || strings.Contains(message, urls[tc.failAt-1]) != unknown {
						t.Fatalf("incorrect attempted upload: %v, URLs %v", err, urls)
					}
					urls = urls[:tc.failAt-1]
				}
				if listed != (len(urls) > 0) || confirmed != strings.Join(urls, "\n") {
					t.Errorf("incorrect confirmed uploads: %v, want %v", err, urls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "general" {
				if calls != 3 || !strings.Contains(stdout.String(), "Commented on pull request #42") {
					t.Fatalf("calls %d, output %s", calls, stdout.String())
				}
				return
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

func TestPlainCloudCommentRejectedWithoutUploading(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repositories/ws/repo/pullrequests/42/comments" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		http.Error(w, "comment denied", http.StatusForbidden)
	}))
	defer server.Close()
	cfg := &config.Config{
		ActiveContext: "default",
		Contexts: map[string]*config.Context{
			"default": {Host: "main", Workspace: "ws", DefaultRepo: "repo"},
		},
		Hosts: map[string]*config.Host{
			"main": {Kind: "cloud", BaseURL: server.URL, Username: "u", Token: "t"},
		},
	}
	var stdout, stderr strings.Builder
	cmd := newCommentCmd(newReviewerTestFactory(cfg, &stdout, &stderr))
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"42", "--text", "Review"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "Downloads") || stdout.Len() != 0 {
		t.Fatalf("expected the original rejection without attachment output, got %v, stdout %q", err, stdout.String())
	}
}
