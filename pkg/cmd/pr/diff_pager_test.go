package pr_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/root"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

type fakePager struct{ io.WriteCloser }

func (fakePager) Enabled() bool                    { return true }
func (p fakePager) Start() (io.WriteCloser, error) { return p.WriteCloser, nil }
func (fakePager) Stop() error                      { return nil }

// slowReader is a pager whose user reads the first screen for a minute.
type slowReader struct {
	n      int
	paused bool
}

func (r *slowReader) Write(p []byte) (int, error) {
	if !r.paused {
		r.paused = true
		time.Sleep(time.Minute)
	}
	r.n += len(p)
	return len(p), nil
}

func (*slowReader) Close() error { return nil }

// contextBody fails a read once the request context ends, as net/http does.
type contextBody struct {
	io.Reader
	ctx context.Context
}

func (b contextBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.Reader.Read(p)
}

func (contextBody) Close() error { return nil }

type diffTransport string

func (body diffTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       contextBody{Reader: strings.NewReader(string(body)), ctx: r.Context()},
		Request:    r,
	}, nil
}

func runPagedCLI(t *testing.T, cfg *config.Config, w io.WriteCloser, body string, args ...string) error {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("BKT_NO_UPDATE_CHECK", "1")
	transport := http.DefaultTransport
	http.DefaultTransport = diffTransport(body)
	defer func() { http.DefaultTransport = transport }()

	cmd, err := root.NewCmdRoot(&cmdutil.Factory{
		ExecutableName: "bkt",
		IOStreams:      &iostreams.IOStreams{In: io.NopCloser(strings.NewReader("")), Out: io.Discard, ErrOut: io.Discard},
		Config:         func() (*config.Config, error) { return cfg, nil },
		Pager:          fakePager{w},
	})
	if err != nil {
		t.Fatalf("NewCmdRoot: %v", err)
	}
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.ExecuteContext(t.Context())
}

func TestDiffPager(t *testing.T) {
	body := strings.Repeat("+ a changed line\n", 20_000)
	for _, tt := range []struct {
		name string
		cfg  *config.Config
		args []string
	}{
		{"pr diff dc", dcConfig("http://bitbucket.test"), []string{"pr", "diff", "1"}},
		{"pr diff cloud", cloudConfig("http://bitbucket.test"), []string{"pr", "diff", "1"}},
		{"commit diff dc", dcConfig("http://bitbucket.test"), []string{"commit", "diff", "a", "b"}},
		{"commit diff cloud", cloudConfig("http://bitbucket.test"), []string{"commit", "diff", "a", "b"}},
	} {
		t.Run(tt.name+" survives a slow reader", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pager := &slowReader{}
				err := runPagedCLI(t, tt.cfg, pager, body, tt.args...)
				if pager.n != len(body) || err != nil {
					t.Errorf("pager got %d of %d bytes, err = %v", pager.n, len(body), err)
				}
			})
		})
		t.Run(tt.name+" ends normally when the pager quits", func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			_ = r.Close()
			defer func() { _ = w.Close() }()
			if err := runPagedCLI(t, tt.cfg, w, body, tt.args...); err != nil {
				t.Errorf("err = %v, want nil after the pager quit", err)
			}
		})
	}
}
