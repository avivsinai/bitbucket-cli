package pr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
	"github.com/avivsinai/bitbucket-cli/pkg/types"
)

func TestExecuteStatusCheckReturnsErrPendingOnTimeoutWithPendingBuilds(t *testing.T) {
	var stdout, stderr bytes.Buffer
	ios := &iostreams.IOStreams{Out: &stdout, ErrOut: &stderr}
	cmd := newStatusCheckTestCommand()

	err := executeStatusCheck(&checksResult{
		ctx: context.Background(),
		ios: ios,
		cmd: cmd,
		opts: &checksOptions{
			ID:          42,
			Wait:        true,
			Interval:    time.Millisecond,
			MaxInterval: time.Millisecond,
			waitForPoll: func(context.Context, time.Duration) error { return context.DeadlineExceeded },
		},
		fetchFunc: func() ([]types.CommitStatus, error) {
			return []types.CommitStatus{{State: "INPROGRESS", Name: "build"}}, nil
		},
		commitSHA: "abc123def456",
		payload:   map[string]any{},
	})
	if !errors.Is(err, cmdutil.ErrPending) {
		t.Fatalf("err = %v, want ErrPending", err)
	}
	if got := stderr.String(); got == "" || !bytes.Contains([]byte(got), []byte("Timeout waiting for builds to complete")) {
		t.Fatalf("stderr = %q", got)
	}
	if got := stdout.String(); got == "" || !bytes.Contains([]byte(got), []byte("INPROGRESS")) {
		t.Fatalf("stdout = %q", got)
	}
}

// A status fetch that times out without --wait used to print "No builds
// found." and exit 0.
func TestExecuteStatusCheckReportsFetchTimeoutWithoutWait(t *testing.T) {
	var stdout bytes.Buffer
	ios := &iostreams.IOStreams{Out: &stdout, ErrOut: &bytes.Buffer{}}

	err := executeStatusCheck(&checksResult{
		ctx:  context.Background(),
		ios:  ios,
		cmd:  newStatusCheckTestCommand(),
		opts: &checksOptions{ID: 42},
		fetchFunc: func() ([]types.CommitStatus, error) {
			return nil, context.DeadlineExceeded
		},
		commitSHA: "abc123def456",
		payload:   map[string]any{},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("stdout = %q, want no output", got)
	}
}

func TestExecuteStatusCheckReturnsErrSilentOnFailedBuilds(t *testing.T) {
	for _, state := range []string{"FAILED", "STOPPED", "CANCELLED"} {
		t.Run(state, func(t *testing.T) {
			var stdout bytes.Buffer
			ios := &iostreams.IOStreams{Out: &stdout, ErrOut: &bytes.Buffer{}}
			cmd := newStatusCheckTestCommand()

			err := executeStatusCheck(&checksResult{
				ctx: context.Background(),
				ios: ios,
				cmd: cmd,
				opts: &checksOptions{
					ID:          99,
					Wait:        true,
					Interval:    time.Millisecond,
					MaxInterval: time.Millisecond,
					waitForPoll: noWaitPoll,
				},
				fetchFunc: func() ([]types.CommitStatus, error) {
					return []types.CommitStatus{{State: "SUCCESSFUL", Name: "lint"}, {State: state, Name: "ci"}}, nil
				},
				commitSHA: "abc123def456",
				payload:   map[string]any{},
			})
			if !errors.Is(err, cmdutil.ErrSilent) {
				t.Fatalf("err = %v, want ErrSilent", err)
			}
			if got := stdout.String(); !strings.Contains(got, state) {
				t.Fatalf("stdout = %q", got)
			}
		})
	}
}

// Exit code 1 means that a build failed. A wait that could not read the status
// used to exit 1 too.
func TestExecuteStatusCheckExitCodeWhenStatusCannotBeRead(t *testing.T) {
	err := executeStatusCheck(&checksResult{
		ctx: context.Background(),
		ios: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		cmd: newStatusCheckTestCommand(),
		opts: &checksOptions{
			ID:          42,
			Wait:        true,
			Interval:    time.Millisecond,
			MaxInterval: time.Millisecond,
			waitForPoll: noWaitPoll,
		},
		fetchFunc: func() ([]types.CommitStatus, error) {
			return nil, errors.New("502 Bad Gateway")
		},
		commitSHA: "abc123def456",
		payload:   map[string]any{},
	})
	var exitErr *cmdutil.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 8 {
		t.Fatalf("err = %#v, want exit code 8", err)
	}
	if !strings.Contains(exitErr.Msg, "502 Bad Gateway") {
		t.Fatalf("message = %q, want the cause", exitErr.Msg)
	}
}

// CI often registers its first build some seconds after a push. An empty first
// poll used to end the wait with exit 0.
func TestExecuteStatusCheckWaitsForFirstBuild(t *testing.T) {
	tests := []struct {
		name       string
		appearsAt  time.Duration // 0 = no build ever appears
		wantErr    error
		wantWaited time.Duration
		wantStderr string
	}{
		{name: "late build fails", appearsAt: 20 * time.Second, wantErr: cmdutil.ErrSilent},
		{name: "no build ever", wantErr: cmdutil.ErrPending, wantWaited: time.Minute, wantStderr: "No builds found after waiting 1m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			var waited time.Duration
			err := executeStatusCheck(&checksResult{
				ctx: context.Background(),
				ios: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &stderr},
				cmd: newStatusCheckTestCommand(),
				opts: &checksOptions{
					ID:          42,
					Wait:        true,
					Interval:    10 * time.Second,
					MaxInterval: 2 * time.Minute,
					waitForPoll: func(_ context.Context, d time.Duration) error {
						waited += d
						return nil
					},
				},
				fetchFunc: func() ([]types.CommitStatus, error) {
					if tt.appearsAt == 0 || waited < tt.appearsAt {
						return nil, nil
					}
					return []types.CommitStatus{{State: "FAILED", Name: "ci"}}, nil
				},
				commitSHA: "abc123def456",
				payload:   map[string]any{},
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantWaited != 0 && waited != tt.wantWaited {
				t.Fatalf("waited %s, want %s", waited, tt.wantWaited)
			}
			if got := stderr.String(); !strings.Contains(got, tt.wantStderr) {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func TestExecuteStatusCheckOpensBrowserForFirstStatusURL(t *testing.T) {
	var opened string
	cmd := newStatusCheckTestCommand()

	err := executeStatusCheck(&checksResult{
		ctx: context.Background(),
		ios: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		cmd: cmd,
		opts: &checksOptions{
			ID:   7,
			Web:  true,
			Wait: false,
		},
		fetchFunc: func() ([]types.CommitStatus, error) {
			return []types.CommitStatus{{State: "SUCCESSFUL", Name: "build", URL: "https://example.com/build/7"}}, nil
		},
		commitSHA: "abc123def456",
		payload:   map[string]any{},
		browserOpen: func(url string) error {
			opened = url
			return nil
		},
	})
	if err != nil {
		t.Fatalf("executeStatusCheck: %v", err)
	}
	if opened != "https://example.com/build/7" {
		t.Fatalf("opened = %q", opened)
	}
}

func TestExecuteStatusCheckReturnsBrowserError(t *testing.T) {
	cmd := newStatusCheckTestCommand()
	wantErr := errors.New("browser boom")

	err := executeStatusCheck(&checksResult{
		ctx: context.Background(),
		ios: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		cmd: cmd,
		opts: &checksOptions{
			ID:   8,
			Web:  true,
			Wait: false,
		},
		fetchFunc: func() ([]types.CommitStatus, error) {
			return []types.CommitStatus{{State: "SUCCESSFUL", Name: "build", URL: "https://example.com/build/8"}}, nil
		},
		commitSHA: "abc123def456",
		payload:   map[string]any{},
		browserOpen: func(string) error {
			return wantErr
		},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want wrapped %v", err, wantErr)
	}
}

func TestFindRemoteByURL(t *testing.T) {
	helperDir := t.TempDir()
	t.Setenv("PATH", helperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PR_TEST_GIT_REMOTE_V_OUTPUT", "origin\thttps://bitbucket.org/ws/repo.git (fetch)\norigin\thttps://bitbucket.org/ws/repo.git (push)\nfork\tgit@bitbucket.org:user/repo.git (fetch)\n")

	writePRGitHelper(t, filepath.Join(helperDir, prGitHelperName()))

	if got := findRemoteByURL(context.Background(), "https://bitbucket.org/ws/repo.git"); got != "origin" {
		t.Fatalf("findRemoteByURL() = %q, want origin", got)
	}
	if got := findRemoteByURL(context.Background(), "git@bitbucket.org:user/repo.git"); got != "fork" {
		t.Fatalf("findRemoteByURL() = %q, want fork", got)
	}
	if got := findRemoteByURL(context.Background(), "https://bitbucket.org/missing/repo.git"); got != "" {
		t.Fatalf("findRemoteByURL() = %q, want empty", got)
	}
}

func TestInferProtocol(t *testing.T) {
	helperDir := t.TempDir()
	t.Setenv("PATH", helperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PR_TEST_GIT_REMOTE_GET_URL_OUTPUT", "git@bitbucket.org:ws/repo.git")

	writePRGitHelper(t, filepath.Join(helperDir, prGitHelperName()))

	if got := inferProtocol(context.Background(), "origin"); got != "ssh" {
		t.Fatalf("inferProtocol() = %q, want ssh", got)
	}

	t.Setenv("PR_TEST_GIT_REMOTE_GET_URL_OUTPUT", "https://bitbucket.org/ws/repo.git")
	if got := inferProtocol(context.Background(), "origin"); got != "https" {
		t.Fatalf("inferProtocol() = %q, want https", got)
	}
}

func newStatusCheckTestCommand() *cobra.Command {
	root := &cobra.Command{Use: "bkt"}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("yaml", false, "")
	root.PersistentFlags().String("jq", "", "")
	root.PersistentFlags().String("template", "", "")

	cmd := &cobra.Command{Use: "checks"}
	root.AddCommand(cmd)
	return cmd
}

func prGitHelperName() string {
	if runtime.GOOS == "windows" {
		return "git.bat"
	}
	return "git"
}

func TestPRGitHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_PR_GIT_HELPER_PROCESS") != "1" {
		return
	}

	args := prTestArgsAfterDoubleDash(os.Args)
	if len(args) >= 2 && args[0] == "remote" && args[1] == "-v" {
		_, _ = os.Stdout.WriteString(os.Getenv("PR_TEST_GIT_REMOTE_V_OUTPUT"))
		os.Exit(0)
	}
	if len(args) >= 2 && args[0] == "remote" && args[1] == "get-url" {
		_, _ = os.Stdout.WriteString(os.Getenv("PR_TEST_GIT_REMOTE_GET_URL_OUTPUT"))
		os.Exit(0)
	}
	os.Exit(1)
}

func prTestArgsAfterDoubleDash(args []string) []string {
	for i, arg := range args {
		if arg == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func writePRGitHelper(t *testing.T, target string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		exe = strings.ReplaceAll(exe, "%", "%%")
		script := "@echo off\r\n" +
			"set GO_WANT_PR_GIT_HELPER_PROCESS=1\r\n" +
			"\"" + exe + "\" -test.run=TestPRGitHelperProcess -- %*\r\n" +
			"exit /b %ERRORLEVEL%\r\n"
		if err := os.WriteFile(target, []byte(script), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", target, err)
		}
		return
	}

	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"remote\" ] && [ \"$2\" = \"-v\" ]; then\n" +
		"  printf '%s' \"$PR_TEST_GIT_REMOTE_V_OUTPUT\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"remote\" ] && [ \"$2\" = \"get-url\" ]; then\n" +
		"  printf '%s' \"$PR_TEST_GIT_REMOTE_GET_URL_OUTPUT\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(target, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(%s): %v", target, err)
	}
}

// runChecksWaitWithDefaultFlags runs `pr checks 42 --wait` against a Cloud
// server at baseURL. The clock is fake: a wait only advances elapsed.
func runChecksWaitWithDefaultFlags(t *testing.T, baseURL string, elapsed *time.Duration) (*cobra.Command, error) {
	t.Helper()
	f := &cmdutil.Factory{
		IOStreams: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		Config: func() (*config.Config, error) {
			return &config.Config{
				ActiveContext: "default",
				Contexts:      map[string]*config.Context{"default": {Host: "main", Workspace: "ws", DefaultRepo: "repo"}},
				Hosts:         map[string]*config.Host{"main": {Kind: "cloud", BaseURL: baseURL, Username: "u", Token: "t"}},
			}, nil
		},
	}

	cmd := newChecksCmd(f)
	cmd.SetContext(context.Background())
	interval, err := cmd.Flags().GetDuration("interval")
	if err != nil {
		t.Fatal(err)
	}
	maxInterval, err := cmd.Flags().GetDuration("max-interval")
	if err != nil {
		t.Fatal(err)
	}
	return cmd, runChecks(cmd, f, &checksOptions{
		ID: 42, Wait: true, Interval: interval, MaxInterval: maxInterval,
		waitForPoll: func(_ context.Context, d time.Duration) error {
			*elapsed += d
			return nil
		},
	})
}

// The poll interval used to grow to 2 minutes, so --wait reported a finished
// build up to 2 minutes late. The clock is fake: a poll only advances it.
func TestChecksWaitPollsOftenEnoughWithDefaultFlags(t *testing.T) {
	const buildTime = 20 * time.Minute
	var elapsed, lastPoll, longestGap time.Duration
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/statuses") {
			_, _ = io.WriteString(w, `{"id":42,"source":{"commit":{"hash":"abc123def456"}}}`)
			return
		}
		polls++
		longestGap = max(longestGap, elapsed-lastPoll)
		lastPoll = elapsed
		state := "INPROGRESS"
		if elapsed >= buildTime {
			state = "SUCCESSFUL"
		}
		_, _ = fmt.Fprintf(w, `{"values":[{"state":%q,"name":"ci"}]}`, state)
	}))
	t.Cleanup(srv.Close)
	cmd, err := runChecksWaitWithDefaultFlags(t, srv.URL, &elapsed)
	if err != nil {
		t.Fatalf("runChecks: %v", err)
	}
	if longestGap > 35*time.Second || polls > 60 {
		t.Fatalf("longest gap between polls = %s in %d polls, want at most 35s in at most 60 polls", longestGap.Round(time.Second), polls)
	}

	// The build is now complete, so this run ends at the first poll.
	cmd.SetArgs([]string{"42", "--wait", "--interval", "3m"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--interval above the default --max-interval: %v", err)
	}
}

// With a 30 s cap on the wait after a failed fetch, three attempts span about
// a minute, and a longer outage late in a build made --wait exit 1.
func TestChecksWaitSurvivesThreeMinuteOutageWithDefaultFlags(t *testing.T) {
	const outageStart, outageEnd, buildTime = 15 * time.Minute, 18 * time.Minute, 20 * time.Minute
	var elapsed time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.HasSuffix(r.URL.Path, "/statuses"):
			_, _ = io.WriteString(w, `{"id":42,"source":{"commit":{"hash":"abc123def456"}}}`)
		case elapsed >= outageStart && elapsed < outageEnd:
			// The HTTP client retries a 5xx with a real sleep, but not a 403.
			w.WriteHeader(http.StatusForbidden)
		case elapsed >= buildTime:
			_, _ = io.WriteString(w, `{"values":[{"state":"SUCCESSFUL","name":"ci"}]}`)
		default:
			_, _ = io.WriteString(w, `{"values":[{"state":"INPROGRESS","name":"ci"}]}`)
		}
	}))
	t.Cleanup(srv.Close)

	if _, err := runChecksWaitWithDefaultFlags(t, srv.URL, &elapsed); err != nil {
		t.Fatalf("--wait gave up %s into the build: %v", elapsed.Round(time.Second), err)
	}
}
