package cmdutil

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
)

type openPager struct{ in io.WriteCloser }

func (openPager) Enabled() bool                    { return true }
func (p openPager) Start() (io.WriteCloser, error) { return p.in, nil }
func (openPager) Stop() error                      { return nil }

func TestWithPagerIgnoresOnlyAPagerThatQuit(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	f := &Factory{Pager: openPager{w}}

	// The server connection breaks while the pager still reads.
	err = f.WithPager(func(io.Writer) error { return syscall.EPIPE })
	if !errors.Is(err, syscall.EPIPE) {
		t.Errorf("broken server connection: err = %v, want EPIPE", err)
	}

	_ = r.Close() // the user quits the pager
	err = f.WithPager(func(out io.Writer) error {
		_, err := io.WriteString(out, "diff")
		return err
	})
	if err != nil {
		t.Errorf("pager quit: err = %v, want nil", err)
	}
}
