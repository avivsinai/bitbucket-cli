package cmdutil

import (
	"errors"
	"io"
	"runtime"
	"sync"
	"syscall"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/bbcloud"
	"github.com/avivsinai/bitbucket-cli/pkg/bbdc"
	"github.com/avivsinai/bitbucket-cli/pkg/browser"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
	"github.com/avivsinai/bitbucket-cli/pkg/pager"
	"github.com/avivsinai/bitbucket-cli/pkg/progress"
	"github.com/avivsinai/bitbucket-cli/pkg/prompter"
)

// Factory wires together shared services used by Cobra commands.
type Factory struct {
	AppVersion     string
	ExecutableName string

	IOStreams *iostreams.IOStreams

	Config func() (*config.Config, error)

	// Optional client builders for tests that need custom transport/retry behavior.
	NewCloudClientFunc func(*config.Host) (*bbcloud.Client, error)
	NewDCClientFunc    func(*config.Host) (*bbdc.Client, error)

	// Lazy-initialised platform helpers.
	Browser  browser.Browser
	Pager    pager.Manager
	Prompter prompter.Interface
	Spinner  progress.Spinner

	once struct {
		cfg sync.Once
	}
	cfg    *config.Config
	cfgErr error
	ioOnce sync.Once
	ios    *iostreams.IOStreams
}

// ResolveConfig loads configuration, caching the result.
func (f *Factory) ResolveConfig() (*config.Config, error) {
	f.once.cfg.Do(func() {
		if f.Config == nil {
			f.cfg, f.cfgErr = config.Load()
			return
		}
		f.cfg, f.cfgErr = f.Config()
	})
	return f.cfg, f.cfgErr
}

// Streams returns process IO streams, initialising them lazily.
func (f *Factory) Streams() (*iostreams.IOStreams, error) {
	f.ioOnce.Do(func() {
		if f.IOStreams != nil {
			f.ios = f.IOStreams
			return
		}
		f.ios = iostreams.System()
	})
	return f.ios, nil
}

// CloudClient returns a Bitbucket Cloud client, using a test override when set.
func (f *Factory) CloudClient(host *config.Host) (*bbcloud.Client, error) {
	if f != nil && f.NewCloudClientFunc != nil {
		return f.NewCloudClientFunc(host)
	}
	return NewCloudClient(host)
}

// DCClient returns a Bitbucket Data Center client, using a test override when set.
func (f *Factory) DCClient(host *config.Host) (*bbdc.Client, error) {
	if f != nil && f.NewDCClientFunc != nil {
		return f.NewDCClientFunc(host)
	}
	return NewDCClient(host)
}

// BrowserOpener returns a Browser, initialising the default system implementation
// when necessary.
func (f *Factory) BrowserOpener() browser.Browser {
	if f.Browser == nil {
		f.Browser = browser.NewSystem()
	}
	return f.Browser
}

// PagerManager returns the pager manager, defaulting to a system-backed
// instance bound to the factory streams.
func (f *Factory) PagerManager() pager.Manager {
	if f.Pager == nil {
		ios, _ := f.Streams()
		f.Pager = pager.NewSystem(ios)
	}
	return f.Pager
}

// WithPager runs write with the pager's input, or with stdout when no pager
// runs. A user who quits the pager before the end is not an error.
func (f *Factory) WithPager(write func(io.Writer) error) error {
	pager := f.PagerManager()
	if pager.Enabled() {
		if in, err := pager.Start(); err == nil {
			defer func() { _ = pager.Stop() }()
			w := &pagerWriter{Writer: in}
			err := write(w)
			if w.quit {
				return nil
			}
			return err
		}
	}
	ios, err := f.Streams()
	if err != nil {
		return err
	}
	return write(ios.Out)
}

// pagerWriter records that the pager closed its input. The error alone does
// not show it: a broken network connection is also EPIPE.
type pagerWriter struct {
	io.Writer
	quit bool
}

func (w *pagerWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.quit = w.quit || isBrokenPipe(err)
	return n, err
}

func isBrokenPipe(err error) bool {
	if runtime.GOOS == "windows" {
		// ERROR_BROKEN_PIPE and ERROR_NO_DATA, as os/exec checks.
		return errors.Is(err, syscall.Errno(109)) || errors.Is(err, syscall.Errno(232))
	}
	return errors.Is(err, syscall.EPIPE)
}

// Prompt returns the prompter helper for interactive input.
func (f *Factory) Prompt() prompter.Interface {
	if f.Prompter == nil {
		ios, _ := f.Streams()
		f.Prompter = prompter.New(ios)
	}
	return f.Prompter
}

// ProgressSpinner exposes a spinner helper for long-running operations.
func (f *Factory) ProgressSpinner() progress.Spinner {
	if f.Spinner == nil {
		ios, _ := f.Streams()
		f.Spinner = progress.NewSpinner(ios)
	}
	return f.Spinner
}
