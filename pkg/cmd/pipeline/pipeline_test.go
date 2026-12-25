package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/bbcloud"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestDefaultPipelineLogStepIDUsesLastReturnedStep(t *testing.T) {
	steps := []bbcloud.PipelineStep{
		{UUID: "{11111111-1111-4111-8111-111111111111}", Name: "Build"},
		{UUID: "{22222222-2222-4222-8222-222222222222}", Name: "Deploy"},
	}

	got, ok := defaultPipelineLogStepID(steps)
	if !ok {
		t.Fatal("expected a default step")
	}
	if got != "{22222222-2222-4222-8222-222222222222}" {
		t.Fatalf("default step = %q, want deploy step", got)
	}
}

func TestDefaultPipelineLogStepIDEmpty(t *testing.T) {
	got, ok := defaultPipelineLogStepID(nil)
	if ok {
		t.Fatal("expected no default step")
	}
	if got != "" {
		t.Fatalf("default step = %q, want empty string", got)
	}
}

func waitOptsForTest() *waitOptions {
	return &waitOptions{
		Wait:        true,
		Interval:    time.Millisecond,
		MaxInterval: time.Millisecond,
		waitForPoll: func(context.Context, time.Duration) error { return nil },
	}
}

func pipelineInState(state, result, stage string) *bbcloud.Pipeline {
	p := &bbcloud.Pipeline{UUID: "{u}", BuildNumber: 7}
	p.State.Name = state
	p.State.Result.Name = result
	p.State.Stage.Name = stage
	p.Target.Ref.Name = "main"
	return p
}

func TestPipelineStatusHelpers(t *testing.T) {
	tests := []struct {
		name      string
		p         *bbcloud.Pipeline
		status    string
		completed bool
		succeeded bool
	}{
		{"in progress running", pipelineInState("IN_PROGRESS", "", "RUNNING"), "IN_PROGRESS (RUNNING)", false, false},
		{"pending", pipelineInState("PENDING", "", ""), "PENDING", false, false},
		{"completed successful", pipelineInState("COMPLETED", "SUCCESSFUL", ""), "COMPLETED SUCCESSFUL", true, true},
		{"completed failed", pipelineInState("COMPLETED", "FAILED", ""), "COMPLETED FAILED", true, false},
		{"completed stopped", pipelineInState("COMPLETED", "STOPPED", ""), "COMPLETED STOPPED", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pipelineStatus(tt.p); got != tt.status {
				t.Errorf("pipelineStatus = %q, want %q", got, tt.status)
			}
			if got := pipelineCompleted(tt.p); got != tt.completed {
				t.Errorf("pipelineCompleted = %v, want %v", got, tt.completed)
			}
			if got := pipelineSucceeded(tt.p); got != tt.succeeded {
				t.Errorf("pipelineSucceeded = %v, want %v", got, tt.succeeded)
			}
		})
	}
}

func TestWaitExitError(t *testing.T) {
	if err := waitExitError(pipelineInState("IN_PROGRESS", "", "RUNNING"), true); !errors.Is(err, cmdutil.ErrPending) {
		t.Errorf("timed out: got %v, want ErrPending", err)
	}
	if err := waitExitError(pipelineInState("COMPLETED", "FAILED", ""), false); !errors.Is(err, cmdutil.ErrSilent) {
		t.Errorf("failed: got %v, want ErrSilent", err)
	}
	if err := waitExitError(pipelineInState("COMPLETED", "SUCCESSFUL", ""), false); err != nil {
		t.Errorf("succeeded: got %v, want nil", err)
	}
}

func TestPollPipelineUntilDoneTransitions(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}

	states := []*bbcloud.Pipeline{
		pipelineInState("IN_PROGRESS", "", "RUNNING"),
		pipelineInState("COMPLETED", "SUCCESSFUL", ""),
	}
	calls := 0
	fetch := func(context.Context) (*bbcloud.Pipeline, error) {
		p := states[min(calls, len(states)-1)]
		calls++
		return p, nil
	}

	got, err := pollPipelineUntilDone(context.Background(), ios, waitOptsForTest(), false, pipelineInState("PENDING", "", ""), fetch)
	if err != nil {
		t.Fatalf("pollPipelineUntilDone: %v", err)
	}
	if !pipelineSucceeded(got) {
		t.Fatalf("final state = %s, want COMPLETED SUCCESSFUL", pipelineStatus(got))
	}
	if !strings.Contains(out.String(), "Pipeline #7 (main): PENDING") {
		t.Errorf("missing initial status in output: %q", out.String())
	}
	if !strings.Contains(out.String(), "COMPLETED SUCCESSFUL") {
		t.Errorf("missing final status in output: %q", out.String())
	}
}

func TestPollPipelineUntilDoneQuietProducesNoOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}

	fetch := func(context.Context) (*bbcloud.Pipeline, error) {
		return pipelineInState("COMPLETED", "SUCCESSFUL", ""), nil
	}
	if _, err := pollPipelineUntilDone(context.Background(), ios, waitOptsForTest(), true, pipelineInState("PENDING", "", ""), fetch); err != nil {
		t.Fatalf("pollPipelineUntilDone: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("quiet poll wrote to stdout: %q", out.String())
	}
}

func TestPollPipelineUntilDoneFetchErrorsExhaust(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}

	fetch := func(context.Context) (*bbcloud.Pipeline, error) {
		return nil, errors.New("boom")
	}
	last, err := pollPipelineUntilDone(context.Background(), ios, waitOptsForTest(), true, pipelineInState("PENDING", "", ""), fetch)
	if err == nil || !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("err = %v, want exhaustion after 3 attempts", err)
	}
	if last == nil || !strings.EqualFold(last.State.Name, "PENDING") {
		t.Fatalf("last = %+v, want the initial pipeline", last)
	}
	if got := strings.Count(errOut.String(), "Warning: error fetching pipeline"); got != 2 {
		t.Errorf("warnings printed = %d, want 2 (third attempt errors out)", got)
	}
}

func TestPollPipelineUntilDoneCancelledDuringWait(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}

	w := waitOptsForTest()
	w.waitForPoll = func(context.Context, time.Duration) error { return context.Canceled }

	fetch := func(context.Context) (*bbcloud.Pipeline, error) {
		t.Fatal("fetch should not be called after cancelled wait")
		return nil, nil
	}
	last, err := pollPipelineUntilDone(context.Background(), ios, w, true, pipelineInState("PENDING", "", ""), fetch)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if last == nil {
		t.Fatal("last should be the initial pipeline")
	}
}

func TestValidateWaitFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no wait no flags", nil, ""},
		{"wait with defaults", []string{"--wait"}, ""},
		{"interval requires wait", []string{"--interval", "5s"}, "--interval requires --wait"},
		{"max-interval requires wait", []string{"--max-interval", "1m"}, "--max-interval requires --wait"},
		{"timeout requires wait", []string{"--timeout", "1m"}, "--timeout requires --wait"},
		{"max below interval", []string{"--wait", "--interval", "1m", "--max-interval", "5s"}, "--max-interval must be >= --interval"},
		{"interval above the default cap", []string{"--wait", "--interval", "3m"}, ""},
		{"negative interval", []string{"--wait", "--interval", "-5s"}, "--interval must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "x"}
			var w waitOptions
			addWaitFlags(cmd, &w, "wait")
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatalf("ParseFlags: %v", err)
			}
			err := validateWaitFlags(cmd, &w)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateWaitFlags: %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("validateWaitFlags = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateRunSelectorFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no selector", nil, ""},
		{"custom selector", []string{"--selector-type", "custom", "--selector-pattern", "deploy-to-production"}, ""},
		{"pull request selector", []string{"--selector-type", "pull-requests", "--selector-pattern", "**"}, ""},
		{"default selector", []string{"--selector-type", "default"}, ""},
		{"pattern without type", []string{"--selector-pattern", "deploy-to-production"}, "--selector-pattern requires --selector-type"},
		{"empty type", []string{"--selector-type="}, "--selector-type cannot be empty"},
		{"type without pattern", []string{"--selector-type", "custom"}, "--selector-pattern is required with --selector-type custom"},
		{"empty pattern", []string{"--selector-type", "custom", "--selector-pattern="}, "--selector-pattern cannot be empty"},
		{"blank pattern", []string{"--selector-type", "custom", "--selector-pattern", "  "}, "--selector-pattern cannot be empty"},
		{"default with pattern", []string{"--selector-type", "default", "--selector-pattern", "main"}, "--selector-pattern cannot be used with --selector-type default"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "run"}
			opts := &runOptions{}
			cmd.Flags().StringVar(&opts.SelectorType, "selector-type", "", "")
			cmd.Flags().StringVar(&opts.SelectorPattern, "selector-pattern", "", "")
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatalf("ParseFlags: %v", err)
			}

			err := validateRunSelectorFlags(cmd, opts)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateRunSelectorFlags: %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("validateRunSelectorFlags = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// Regression test for the steps-fetch context wiring: cancelling the command
// context while the steps request is in flight must abort it immediately
// (a detached context would hang until the 10s fetch deadline instead).
func TestPipelineViewStepsFetchHonorsCommandCancellation(t *testing.T) {
	pipelineJSON := `{"uuid":"{a1b2c3d4-e5f6-4890-abcd-ef1234567890}","build_number":1,"state":{"name":"COMPLETED","result":{"name":"SUCCESSFUL"}},"target":{"ref":{"name":"main"}}}`
	stepsReached := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/steps") {
			select {
			case stepsReached <- struct{}{}:
			default:
			}
			<-r.Context().Done() // hold the request open until the client aborts
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pipelineJSON))
	}))
	defer srv.Close()

	cfg := &config.Config{
		ActiveContext: "default",
		Contexts: map[string]*config.Context{
			"default": {Host: "cloud", Workspace: "ws", DefaultRepo: "repo"},
		},
		Hosts: map[string]*config.Host{
			"cloud": {Kind: "cloud", BaseURL: srv.URL, Username: "u", Token: "t"},
		},
	}

	var out, errOut bytes.Buffer
	f := &cmdutil.Factory{
		AppVersion:     "test",
		ExecutableName: "bkt",
		IOStreams:      &iostreams.IOStreams{Out: &out, ErrOut: &errOut},
		Config:         func() (*config.Config, error) { return cfg, nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-stepsReached
		cancel()
	}()

	cmd := newViewCmd(f)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"1"})

	start := time.Now()
	err := cmd.ExecuteContext(ctx)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("view took %v; steps fetch ignored command cancellation", elapsed)
	}
}

const testPipelineUUID = "{a1b2c3d4-e5f6-4890-abcd-ef1234567890}"

func pipelineJSONBody(state, result string) string {
	res := ""
	if result != "" {
		res = fmt.Sprintf(`,"result":{"name":%q}`, result)
	}
	return fmt.Sprintf(`{"uuid":%q,"build_number":1,"state":{"name":%q%s},"target":{"ref":{"name":"main"}}}`, testPipelineUUID, state, res)
}

// fakePipelineServer serves TriggerPipeline (POST), GetPipeline (GET), and
// ListPipelineSteps. Successive GET pipeline calls walk through states.
func fakePipelineServer(t *testing.T, trigger [2]string, states [][2]string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	getCalls := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/steps"):
			_, _ = w.Write([]byte(`{"values":[]}`))
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(pipelineJSONBody(trigger[0], trigger[1])))
		default:
			mu.Lock()
			idx := min(getCalls, len(states)-1)
			getCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(pipelineJSONBody(states[idx][0], states[idx][1])))
		}
	}))
}

func pipelineTestFactory(srvURL string) (*cmdutil.Factory, *bytes.Buffer, *bytes.Buffer) {
	cfg := &config.Config{
		ActiveContext: "default",
		Contexts: map[string]*config.Context{
			"default": {Host: "cloud", Workspace: "ws", DefaultRepo: "repo"},
		},
		Hosts: map[string]*config.Host{
			"cloud": {Kind: "cloud", BaseURL: srvURL, Username: "u", Token: "t"},
		},
	}
	var out, errOut bytes.Buffer
	f := &cmdutil.Factory{
		AppVersion:     "test",
		ExecutableName: "bkt",
		IOStreams:      &iostreams.IOStreams{Out: &out, ErrOut: &errOut},
		Config:         func() (*config.Config, error) { return cfg, nil },
	}
	return f, &out, &errOut
}

// registerOutputFlags mirrors the root command's persistent output flags so
// ResolveOutputSettings sees them on the test command (its own root).
func registerOutputFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().Bool("json", false, "")
	cmd.PersistentFlags().Bool("yaml", false, "")
	cmd.PersistentFlags().String("format", "", "")
	cmd.PersistentFlags().String("jq", "", "")
	cmd.PersistentFlags().String("template", "", "")
}

func TestPipelineViewWaitTimeoutReturnsErrPending(t *testing.T) {
	srv := fakePipelineServer(t, [2]string{"", ""}, [][2]string{{"IN_PROGRESS", ""}})
	defer srv.Close()

	f, out, errOut := pipelineTestFactory(srv.URL)
	cmd := newViewCmd(f)
	registerOutputFlags(cmd)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"1", "--wait", "--timeout", "200ms"})

	err := cmd.Execute()
	if !errors.Is(err, cmdutil.ErrPending) {
		t.Fatalf("err = %v, want ErrPending", err)
	}
	if !strings.Contains(errOut.String(), "Timeout waiting for pipeline") {
		t.Errorf("stderr missing timeout notice: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "IN_PROGRESS") {
		t.Errorf("stdout missing final pipeline payload: %q", out.String())
	}
}

func TestPipelineViewWaitFailedReturnsErrSilent(t *testing.T) {
	srv := fakePipelineServer(t, [2]string{"", ""}, [][2]string{{"COMPLETED", "FAILED"}})
	defer srv.Close()

	f, out, _ := pipelineTestFactory(srv.URL)
	cmd := newViewCmd(f)
	registerOutputFlags(cmd)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"1", "--wait"})

	err := cmd.Execute()
	if !errors.Is(err, cmdutil.ErrSilent) {
		t.Fatalf("err = %v, want ErrSilent", err)
	}
	if !strings.Contains(out.String(), "FAILED") {
		t.Errorf("stdout missing failed status: %q", out.String())
	}
}

func TestPipelineRunWaitStructuredOutputPurity(t *testing.T) {
	srv := fakePipelineServer(t, [2]string{"PENDING", ""}, [][2]string{{"COMPLETED", "SUCCESSFUL"}})
	defer srv.Close()

	f, out, _ := pipelineTestFactory(srv.URL)
	cmd := newRunCmd(f)
	registerOutputFlags(cmd)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--ref", "main", "--wait", "--json", "--interval", "1s", "--max-interval", "1s"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var doc struct {
		Pipeline struct {
			State struct {
				Name   string `json:"name"`
				Result struct {
					Name string `json:"name"`
				} `json:"result"`
			} `json:"state"`
		} `json:"pipeline"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("stdout is not a single clean JSON document: %v\n%q", err, out.String())
	}
	if doc.Pipeline.State.Result.Name != "SUCCESSFUL" {
		t.Errorf("final result = %q, want SUCCESSFUL", doc.Pipeline.State.Result.Name)
	}
	if strings.Contains(out.String(), "Triggered") {
		t.Errorf("trigger progress text leaked into structured stdout: %q", out.String())
	}
}

func TestPipelineRunSendsSelector(t *testing.T) {
	var body struct {
		Target struct {
			Type     string            `json:"type"`
			RefType  string            `json:"ref_type"`
			RefName  string            `json:"ref_name"`
			Selector map[string]string `json:"selector"`
		} `json:"target"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/repositories/ws/repo/pipelines/" {
			t.Errorf("path = %q, want pipeline endpoint", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pipelineJSONBody("PENDING", "")))
	}))
	defer srv.Close()

	f, _, _ := pipelineTestFactory(srv.URL)
	cmd := newRunCmd(f)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{
		"--ref", "master",
		"--selector-type", "custom",
		"--selector-pattern", "deploy-to-production",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if body.Target.Type != "pipeline_ref_target" || body.Target.RefType != "branch" || body.Target.RefName != "master" {
		t.Errorf("unexpected target: %+v", body.Target)
	}
	if got := body.Target.Selector["type"]; got != "custom" {
		t.Errorf("selector type = %q, want custom", got)
	}
	if got := body.Target.Selector["pattern"]; got != "deploy-to-production" {
		t.Errorf("selector pattern = %q, want deploy-to-production", got)
	}
}

// `--var LIST=a,b` used to fail with `invalid variable "b"` because the flag
// split its value on the comma.
func TestPipelineRunVarKeepsCommas(t *testing.T) {
	var body struct {
		Variables []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"variables"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pipelineJSONBody("PENDING", "")))
	}))
	defer srv.Close()

	f, _, _ := pipelineTestFactory(srv.URL)
	cmd := newRunCmd(f)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--var", "LIST=a,b"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(body.Variables) != 1 || body.Variables[0].Key != "LIST" || body.Variables[0].Value != "a,b" {
		t.Fatalf("variables = %+v, want one LIST=a,b", body.Variables)
	}
}

func TestPipelineRunRejectsArguments(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	f, _, _ := pipelineTestFactory(srv.URL)
	cmd := newRunCmd(f)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"deploy-to-production"})

	if err := cmd.Execute(); err == nil {
		t.Fatal("expected positional argument to be rejected")
	}
	if called {
		t.Fatal("request was sent for invalid positional argument")
	}
}

func TestPipelineRunWaitNonTTYPrintsStatusOnce(t *testing.T) {
	srv := fakePipelineServer(t, [2]string{"PENDING", ""}, [][2]string{{"COMPLETED", "SUCCESSFUL"}})
	defer srv.Close()

	f, out, _ := pipelineTestFactory(srv.URL)
	cmd := newRunCmd(f)
	registerOutputFlags(cmd)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--ref", "main", "--wait", "--interval", "1s", "--max-interval", "1s"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := strings.Count(out.String(), "COMPLETED SUCCESSFUL"); got != 1 {
		t.Errorf("terminal status printed %d times, want exactly once:\n%q", got, out.String())
	}
	if got := strings.Count(out.String(), "Triggered pipeline"); got != 1 {
		t.Errorf("trigger line printed %d times, want exactly once", got)
	}
}

func TestWaitForPipelineCancellation(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}
	cmd := &cobra.Command{Use: "x"}
	cmd.SetContext(context.Background())

	w := &waitOptions{Wait: true, Interval: time.Millisecond, MaxInterval: time.Millisecond,
		waitForPoll: func(context.Context, time.Duration) error { return context.Canceled }}

	p, timedOut, err := waitForPipeline(cmd, ios, w, pipelineInState("IN_PROGRESS", "", "RUNNING"), func(context.Context) (*bbcloud.Pipeline, error) {
		t.Fatal("fetch must not run after cancellation")
		return nil, nil
	})
	if err != nil || p != nil || timedOut {
		t.Fatalf("got (%v, %v, %v), want (nil, false, nil) on cancellation", p, timedOut, err)
	}
	if !strings.Contains(errOut.String(), "Operation cancelled") {
		t.Errorf("stderr missing cancellation notice: %q", errOut.String())
	}
}

func TestWaitForPipelineTimeout(t *testing.T) {
	var out, errOut bytes.Buffer
	ios := &iostreams.IOStreams{Out: &out, ErrOut: &errOut}
	cmd := &cobra.Command{Use: "x"}
	cmd.SetContext(context.Background())

	w := &waitOptions{Wait: true, Interval: time.Millisecond, MaxInterval: time.Millisecond,
		waitForPoll: func(context.Context, time.Duration) error { return context.DeadlineExceeded }}

	p, timedOut, err := waitForPipeline(cmd, ios, w, pipelineInState("IN_PROGRESS", "", "RUNNING"), func(context.Context) (*bbcloud.Pipeline, error) {
		return pipelineInState("IN_PROGRESS", "", "RUNNING"), nil
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if p == nil || !timedOut {
		t.Fatalf("got (%v, timedOut=%v), want last pipeline with timedOut=true", p, timedOut)
	}
	if !strings.Contains(errOut.String(), "Timeout waiting for pipeline") {
		t.Errorf("stderr missing timeout notice: %q", errOut.String())
	}
}

// Exit code 1 means that the pipeline failed, so an unknown result needs another code.
func TestWaitForPipelineUnreadableStatusExits8(t *testing.T) {
	ios := &iostreams.IOStreams{Out: io.Discard, ErrOut: io.Discard}
	cmd := &cobra.Command{Use: "x"}
	cmd.SetContext(context.Background())

	_, _, err := waitForPipeline(cmd, ios, waitOptsForTest(), pipelineInState("IN_PROGRESS", "", "RUNNING"), func(context.Context) (*bbcloud.Pipeline, error) {
		return nil, errors.New("boom")
	})
	var exitErr *cmdutil.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 8 || !strings.Contains(exitErr.Msg, "boom") {
		t.Fatalf("err = %#v, want exit code 8 with the cause", err)
	}
}

// The poll interval used to grow to 2 minutes, so --wait reported a finished
// pipeline up to 2 minutes late. The clock is fake: a poll only advances it.
func TestPipelineWaitPollsOftenEnoughWithDefaultFlags(t *testing.T) {
	const buildTime = 20 * time.Minute
	var elapsed, lastPoll, longestGap time.Duration
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polls++
		longestGap = max(longestGap, elapsed-lastPoll)
		lastPoll = elapsed
		if elapsed >= buildTime {
			_, _ = w.Write([]byte(pipelineJSONBody("COMPLETED", "SUCCESSFUL")))
			return
		}
		_, _ = w.Write([]byte(pipelineJSONBody("IN_PROGRESS", "")))
	}))
	t.Cleanup(srv.Close)
	client, err := bbcloud.New(bbcloud.Options{BaseURL: srv.URL, Username: "u", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{Use: "x"}
	cmd.SetContext(context.Background())
	w := &waitOptions{waitForPoll: func(_ context.Context, d time.Duration) error {
		elapsed += d
		return nil
	}}
	addWaitFlags(cmd, w, "")
	ios := &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
	_, timedOut, err := waitForPipeline(cmd, ios, w, pipelineInState("PENDING", "", ""), func(ctx context.Context) (*bbcloud.Pipeline, error) {
		return client.GetPipeline(ctx, "ws", "repo", "{550e8400-e29b-41d4-a716-446655440000}")
	})
	if err != nil || timedOut {
		t.Fatalf("waitForPipeline: timedOut=%v err=%v", timedOut, err)
	}
	if longestGap > 35*time.Second || polls > 60 {
		t.Fatalf("longest gap between polls = %s in %d polls, want at most 35s in at most 60 polls", longestGap.Round(time.Second), polls)
	}
}

// With a 30 s cap on the wait after a failed fetch, three attempts span about
// a minute, and a longer outage late in a build made --wait exit 1.
func TestPipelineWaitSurvivesThreeMinuteOutageWithDefaultFlags(t *testing.T) {
	const outageStart, outageEnd, buildTime = 15 * time.Minute, 18 * time.Minute, 20 * time.Minute
	var elapsed time.Duration
	cmd := &cobra.Command{Use: "x"}
	cmd.SetContext(context.Background())
	w := &waitOptions{waitForPoll: func(_ context.Context, d time.Duration) error {
		elapsed += d
		return nil
	}}
	addWaitFlags(cmd, w, "")
	if err := cmd.ParseFlags([]string{"--wait"}); err != nil {
		t.Fatal(err)
	}
	if err := validateWaitFlags(cmd, w); err != nil {
		t.Fatal(err)
	}
	ios := &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
	_, timedOut, err := waitForPipeline(cmd, ios, w, pipelineInState("PENDING", "", ""), func(context.Context) (*bbcloud.Pipeline, error) {
		switch {
		case elapsed >= outageStart && elapsed < outageEnd:
			return nil, errors.New("503 Service Unavailable")
		case elapsed >= buildTime:
			return pipelineInState("COMPLETED", "SUCCESSFUL", ""), nil
		default:
			return pipelineInState("IN_PROGRESS", "", ""), nil
		}
	})
	if err != nil || timedOut {
		t.Fatalf("--wait gave up %s into the build: timedOut=%v err=%v", elapsed.Round(time.Second), timedOut, err)
	}
}
