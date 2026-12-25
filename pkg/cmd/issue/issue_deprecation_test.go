package issue

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

// Bitbucket Cloud answers 410 Gone (CHANGE-3071) for every issues endpoint
// since Atlassian removed the tracker; bkt must say so instead of calling it.
func TestIssueCommandsReportRemoval(t *testing.T) {
	for _, args := range [][]string{
		{"list"},
		{"create", "--title", "Bug", "--no-such-flag"},
		{"attachment", "upload", "1", "log.txt"},
	} {
		if err := executeIssue(&strings.Builder{}, args...); !errors.Is(err, errIssuesRemoved) {
			t.Errorf("issue %q error = %v, want %v", args, err, errIssuesRemoved)
		}
	}
}

func TestIssueHelpExplainsRemoval(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"list", "-h"}} {
		var out strings.Builder
		if err := executeIssue(&out, args...); err != nil {
			t.Errorf("issue %q error = %v, want help", args, err)
		}
		if !strings.Contains(out.String(), "Atlassian removed the Bitbucket Cloud issue tracker") {
			t.Errorf("issue %q help does not explain the removal:\n%s", args, out.String())
		}
	}
}

func executeIssue(out io.Writer, args ...string) error {
	f := &cmdutil.Factory{
		AppVersion:     "test",
		ExecutableName: "bkt",
		IOStreams:      &iostreams.IOStreams{Out: out, ErrOut: out},
		Config: func() (*config.Config, error) {
			return &config.Config{
				ActiveContext: "default",
				Contexts:      map[string]*config.Context{"default": {Host: "cloud", Workspace: "ws", DefaultRepo: "repo"}},
				Hosts:         map[string]*config.Host{"cloud": {Kind: "cloud", BaseURL: "https://api.bitbucket.org/2.0", Token: "t"}},
			}, nil
		},
	}

	cmd := NewCmdIssue(f)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetOut(out)
	cmd.SetArgs(append([]string{}, args...)) // nil would mean os.Args
	return cmd.Execute()
}
