package httpx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type pipeListener chan net.Conn

func (l pipeListener) Accept() (net.Conn, error) {
	conn, ok := <-l
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (l pipeListener) Close() error   { return nil }
func (l pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

// newPipeClient returns a client with default limits that talks to handler over
// in-memory connections, so that a synctest bubble controls the clock. It uses
// HTTP/2 without TLS when http2 is set.
func newPipeClient(t *testing.T, http2 bool, handler http.HandlerFunc) *Client {
	t.Helper()
	var protocols http.Protocols
	protocols.SetHTTP1(!http2)
	protocols.SetUnencryptedHTTP2(http2)

	listener := make(pipeListener)
	server := &http.Server{Handler: handler, Protocols: &protocols}
	go func() { _ = server.Serve(listener) }()
	transport := &http.Transport{
		Protocols: &protocols,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			clientConn, serverConn := net.Pipe()
			listener <- serverConn
			return clientConn, nil
		},
	}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		close(listener)
		_ = server.Shutdown(context.Background())
	})

	client, err := New(Options{BaseURL: "http://bitbucket.test", Retry: RetryPolicy{MaxAttempts: 1}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.httpClient.Transport = transport
	return client
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The limit on a streamed response counts the time the server is silent, not
// the time the consumer (for example a person in a pager) takes to read.
func TestStreamedResponseLimitCountsOnlyServerSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newPipeClient(t, true, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "first ")
			_ = http.NewResponseController(w).Flush()
			time.Sleep(4 * time.Minute)
			_, _ = io.WriteString(w, "second")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		})
		req, err := client.NewRequest(t.Context(), http.MethodGet, "/diff", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}

		var got strings.Builder
		start := time.Now()
		err = client.Do(req, writerFunc(func(p []byte) (int, error) {
			time.Sleep(5 * time.Minute)
			return got.Write(p)
		}))

		if got.String() != "first second" {
			t.Errorf("streamed body = %q, want %q (err: %v)", got.String(), "first second", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want a deadline error for the silent server", err)
		}
		if elapsed := time.Since(start); elapsed > 11*time.Minute {
			t.Errorf("a silent server held the call for %v", elapsed)
		}
	})
}

func TestSlowUploadUsesCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newPipeClient(t, false, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(time.Minute) // a slow link
			_, _ = io.Copy(io.Discard, r.Body)
			time.Sleep(time.Minute) // the server stores the file
			w.WriteHeader(http.StatusCreated)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		req, err := client.NewMultipartRequest(ctx, http.MethodPost, "/downloads", []MultipartFile{
			{FieldName: "files", FileName: "big.bin", Reader: strings.NewReader(strings.Repeat("x", 1<<20))},
		})
		if err != nil {
			t.Fatalf("NewMultipartRequest: %v", err)
		}
		if err := client.Do(req, nil); err != nil {
			t.Errorf("two-minute upload with a five-minute deadline failed: %v", err)
		}
	})
}
