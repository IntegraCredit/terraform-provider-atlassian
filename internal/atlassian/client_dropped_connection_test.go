package atlassian

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// dropKind is how dropServer breaks a connection.
type dropKind string

const (
	// dropReset resets the connection before any response.
	dropReset dropKind = "reset"
	// dropClose closes the connection before any response.
	dropClose dropKind = "close"
	// dropMidBody sends the headers and part of the body, then closes.
	dropMidBody dropKind = "mid-body"
)

// dropServer breaks the connection of the first drops requests the way kind
// says, then answers 200 {"ok":true}. It counts the requests it gets.
func dropServer(t *testing.T, kind dropKind, drops int32) (*Client, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > drops {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"ok":true}`)) //nolint:errcheck
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijacking the connection: %s", err)
			return
		}
		switch kind {
		case dropReset:
			_ = conn.(*net.TCPConn).SetLinger(0)
		case dropMidBody:
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 50\r\n\r\n{\"ok\"")
			_ = buf.Flush()
		}
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	return client, &requests
}

// TestDroppedConnectionRetry retries an idempotent request whose connection
// drops, before the response or while its body arrives, and returns the
// retry's response with its body. A POST or PATCH is sent once and fails,
// unless it is marked Idempotent.
func TestDroppedConnectionRetry(t *testing.T) {
	tests := []struct {
		method       string
		opts         []RequestOption
		wantRequests int32
	}{
		{method: http.MethodGet, wantRequests: 2},
		{method: http.MethodPut, wantRequests: 2},
		{method: http.MethodDelete, wantRequests: 2},
		{method: http.MethodPost, wantRequests: 1},
		{method: http.MethodPatch, wantRequests: 1},
		{method: http.MethodPost, opts: []RequestOption{Idempotent()}, wantRequests: 2},
	}

	for _, kind := range []dropKind{dropReset, dropClose, dropMidBody} {
		for _, tt := range tests {
			name := string(kind) + " " + tt.method
			if len(tt.opts) > 0 {
				name += " idempotent"
			}
			t.Run(name, func(t *testing.T) {
				waits := noBackoff(t)
				client, requests := dropServer(t, kind, 1)

				resp, err := client.Do(context.Background(), tt.method, "/test", []byte(`{"name":"x"}`), tt.opts...)
				if got := requests.Load(); got != tt.wantRequests {
					t.Errorf("requests = %d, want %d", got, tt.wantRequests)
				}
				if tt.wantRequests == 1 {
					if kind == dropMidBody {
						// The response arrived; its caller sees the drop
						// when it reads the body.
						if err != nil {
							t.Fatalf("unexpected error: %s", err)
						}
						defer resp.Body.Close()
						if _, err := io.ReadAll(resp.Body); err == nil {
							t.Errorf("reading the body: no error, want the dropped connection")
						}
					} else if err == nil || !strings.Contains(err.Error(), "executing request") {
						t.Errorf("error = %v, want the dropped connection", err)
					}
					if len(*waits) != 0 {
						t.Errorf("backoff attempts = %v, want none", *waits)
					}
					return
				}

				if err != nil {
					t.Fatalf("unexpected error: %s", err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatalf("reading the body: %s", err)
				}
				if resp.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
					t.Errorf("response = %d %s, want 200 {\"ok\":true}", resp.StatusCode, body)
				}
				if !slices.Equal(*waits, []int{0}) {
					t.Errorf("backoff attempts = %v, want [0]", *waits)
				}
			})
		}
	}
}

// TestDroppedConnectionRetriesRunOut stops after maxRetries retries of a
// connection that keeps dropping, and fails with the drop.
func TestDroppedConnectionRetriesRunOut(t *testing.T) {
	for _, kind := range []dropKind{dropReset, dropMidBody} {
		t.Run(string(kind), func(t *testing.T) {
			waits := noBackoff(t)
			client, requests := dropServer(t, kind, maxRetries+1)

			var result map[string]any
			err := client.Get(context.Background(), "/test", &result)
			if err == nil {
				t.Fatalf("no error, want the dropped connection")
			}
			if got := requests.Load(); got != maxRetries+1 {
				t.Errorf("requests = %d, want %d", got, maxRetries+1)
			}
			want := make([]int, maxRetries)
			for i := range want {
				want[i] = i
			}
			if !slices.Equal(*waits, want) {
				t.Errorf("backoff attempts = %v, want %v", *waits, want)
			}
		})
	}
}

// TestConnectionErrorNotRetried fails at once on a connection error that is
// not a drop, such as a refused connection, so a wrong URL fails fast.
func TestConnectionErrorNotRetried(t *testing.T) {
	waits := noBackoff(t)
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	client, err := NewClient(ClientConfig{URL: url, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	var result map[string]any
	if err := client.Get(context.Background(), "/test", &result); err == nil || !strings.Contains(err.Error(), "executing request") {
		t.Errorf("error = %v, want the refused connection", err)
	}
	if len(*waits) != 0 {
		t.Errorf("backoff attempts = %v, want none", *waits)
	}
}

// TestDroppedConnectionAfterCancel does not retry a drop once the request's
// context is cancelled.
func TestDroppedConnectionAfterCancel(t *testing.T) {
	waits := noBackoff(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		cancel()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijacking the connection: %s", err)
			return
		}
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	var result map[string]any
	if err := client.Get(ctx, "/test", &result); err == nil {
		t.Errorf("no error, want the cancelled request")
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
	if len(*waits) != 0 {
		t.Errorf("backoff attempts = %v, want none", *waits)
	}
}
