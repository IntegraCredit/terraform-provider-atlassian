package atlassian

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientWithEnvVars(t *testing.T) {
	t.Setenv("ATLASSIAN_URL", "https://test.atlassian.net")
	t.Setenv("ATLASSIAN_USER", "user@example.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	client, err := NewClient(ClientConfig{Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if client.BaseURL() != "https://test.atlassian.net" {
		t.Errorf("expected base URL %q, got %q", "https://test.atlassian.net", client.BaseURL())
	}
}

func TestNewClientExplicitOverridesEnv(t *testing.T) {
	t.Setenv("ATLASSIAN_URL", "https://env.atlassian.net")
	t.Setenv("ATLASSIAN_USER", "env@example.com")
	t.Setenv("ATLASSIAN_TOKEN", "env-token")

	client, err := NewClient(ClientConfig{
		URL:     "https://explicit.atlassian.net",
		User:    "explicit@example.com",
		Token:   "explicit-token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if client.BaseURL() != "https://explicit.atlassian.net" {
		t.Errorf("expected base URL %q, got %q", "https://explicit.atlassian.net", client.BaseURL())
	}
	if client.user != "explicit@example.com" {
		t.Errorf("expected user %q, got %q", "explicit@example.com", client.user)
	}
	if client.token != "explicit-token" {
		t.Errorf("expected token %q, got %q", "explicit-token", client.token)
	}
}

func TestNewClientMissingCredentials(t *testing.T) {
	// Clear env vars (t.Setenv auto-restores after test)
	t.Setenv("ATLASSIAN_URL", "")
	t.Setenv("ATLASSIAN_USER", "")
	t.Setenv("ATLASSIAN_TOKEN", "")

	_, err := NewClient(ClientConfig{})
	if err == nil {
		t.Fatal("expected error for missing credentials")
	}

	_, err = NewClient(ClientConfig{URL: "https://test.atlassian.net"})
	if err == nil {
		t.Fatal("expected error for missing user")
	}

	_, err = NewClient(ClientConfig{URL: "https://test.atlassian.net", User: "user@example.com"})
	if err == nil {
		t.Fatal("expected error for missing token")
	}
}

func TestNewClientTrimsTrailingSlash(t *testing.T) {
	client, err := NewClient(ClientConfig{
		URL:     "https://test.atlassian.net/",
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if client.BaseURL() != "https://test.atlassian.net" {
		t.Errorf("expected trailing slash to be trimmed, got %q", client.BaseURL())
	}
}

func TestNewRequestSetsHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "terraform-provider-atlassian/1.0.0" {
			t.Errorf("unexpected User-Agent: %s", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected Accept: %s", r.Header.Get("Accept"))
		}

		user, token, ok := r.BasicAuth()
		if !ok {
			t.Error("expected basic auth to be set")
		}
		if user != "user@example.com" {
			t.Errorf("unexpected user: %s", user)
		}
		if token != "test-token" {
			t.Errorf("unexpected token: %s", token)
		}

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "test-token",
		Version: "1.0.0",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	req, err := client.newRequest(context.Background(), "GET", "/test", nil)
	if err != nil {
		t.Fatalf("unexpected error creating request: %s", err)
	}

	resp, err := client.httpClient.Do(req)
	if err != nil {
		t.Fatalf("unexpected error doing request: %s", err)
	}
	defer resp.Body.Close()
}

func TestRateLimitRetry(t *testing.T) {
	var attempts atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		if attempt == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	resp, err := client.Do(context.Background(), "GET", "/test", nil)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	defer resp.Body.Close()

	if attempts.Load() != 2 {
		t.Errorf("expected 2 attempts, got %d", attempts.Load())
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}
}

func TestRetryPreservesPostBody(t *testing.T) {
	var bodies []string
	var attempts atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(bodyBytes))

		attempt := attempts.Add(1)
		if attempt == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	body := []byte(`{"name":"test-project"}`)
	resp, err := client.Do(context.Background(), "POST", "/test", body)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	defer resp.Body.Close()

	if len(bodies) != 2 {
		t.Fatalf("expected 2 attempts, got %d", len(bodies))
	}
	if bodies[0] != bodies[1] {
		t.Errorf("body not preserved across retries: %q vs %q", bodies[0], bodies[1])
	}
	if bodies[0] != `{"name":"test-project"}` {
		t.Errorf("unexpected body: %s", bodies[0])
	}
}

func TestQueryEscape(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"hello world", "hello+world"},
		{"foo@bar.com", "foo%40bar.com"},
		{"simple", "simple"},
	}

	for _, tt := range tests {
		result := QueryEscape(tt.input)
		if result != tt.expected {
			t.Errorf("QueryEscape(%q) = %q, want %q", tt.input, result, tt.expected)
		}
	}
}

func TestResponseHeaderTimeoutFires(t *testing.T) {
	blocked := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-blocked // never send headers
	}))
	defer func() {
		close(blocked)
		server.Close()
	}()

	client, err := NewClient(ClientConfig{
		URL:                   server.URL,
		User:                  "user@example.com",
		Token:                 "token",
		Version:               "test",
		ResponseHeaderTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	start := time.Now()
	_, err = client.Do(context.Background(), "GET", "/test", nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from response header timeout, got nil")
	}
	if elapsed > 2*time.Second {
		t.Errorf("expected fast timeout, took %v", elapsed)
	}
}

func TestSleepWithContextAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	err := sleepWithContext(ctx, 10*time.Second)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("expected context error, got nil")
	}
	if elapsed > 100*time.Millisecond {
		t.Errorf("expected immediate return, took %v", elapsed)
	}
}

func TestSleepWithContextCancelledDuringSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	err := sleepWithContext(ctx, 10*time.Second)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("expected context error, got nil")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("expected early return, took %v", elapsed)
	}
}

func TestParseRetryAfterCap(t *testing.T) {
	tests := []struct {
		header   string
		wantMax  time.Duration
		wantExact time.Duration
	}{
		{"600", 60 * time.Second, 60 * time.Second},  // 10 minutes → capped to 60s
		{"3600", 60 * time.Second, 60 * time.Second}, // 1 hour → capped to 60s
		{"30", 60 * time.Second, 30 * time.Second},   // within limit → unchanged
		{"60", 60 * time.Second, 60 * time.Second},   // exactly at limit
		{"0", 60 * time.Second, baseDelay},            // zero → baseDelay
		{"", 60 * time.Second, baseDelay},             // empty → baseDelay
		{"abc", 60 * time.Second, baseDelay},          // invalid → baseDelay
	}

	for _, tt := range tests {
		d := parseRetryAfter(tt.header)
		if d > tt.wantMax {
			t.Errorf("parseRetryAfter(%q) = %v, exceeds max %v", tt.header, d, tt.wantMax)
		}
		if d != tt.wantExact {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tt.header, d, tt.wantExact)
		}
	}
}

func TestDoContextCancelledDuringRetryWait(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "100") // 100s → capped to 60s → still cancelled quickly
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err = client.Do(ctx, "GET", "/test", nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from context cancellation, got nil")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("expected early return from context cancellation, took %v", elapsed)
	}
	if attempts.Load() != 1 {
		t.Errorf("expected 1 attempt before cancellation, got %d", attempts.Load())
	}
}

func TestGetWithStatus404(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	var result map[string]interface{}
	status, err := client.GetWithStatus(context.Background(), "/not-found", &result)
	if err != nil {
		t.Fatalf("expected nil error for 404, got: %s", err)
	}
	if status != 404 {
		t.Errorf("expected status 404, got %d", status)
	}
}

func TestPostWithStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method != http.MethodPost:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.URL.Path == "/found" && string(body) == `{"ids":["1"]}`:
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"name":"one"}`)) //nolint:errcheck
		case r.URL.Path == "/bad":
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"errorMessages":["bad"]}`)) //nolint:errcheck
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(ClientConfig{
		URL:     server.URL,
		User:    "user@example.com",
		Token:   "token",
		Version: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	body := map[string][]string{"ids": {"1"}}

	var found struct{ Name string }
	status, err := client.PostWithStatus(context.Background(), "/found", body, &found)
	if err != nil || status != http.StatusOK || found.Name != "one" {
		t.Errorf("found: status %d, err %v, name %q; want 200, nil, \"one\"", status, err, found.Name)
	}

	status, err = client.PostWithStatus(context.Background(), "/not-found", body, &found)
	if err != nil || status != http.StatusNotFound {
		t.Errorf("not found: status %d, err %v; want 404 and nil", status, err)
	}

	status, err = client.PostWithStatus(context.Background(), "/bad", body, &found)
	if err == nil || status != http.StatusBadRequest {
		t.Errorf("bad request: status %d, err %v; want 400 and an error", status, err)
	}
}

// serverErrorOnce answers 502 to the first request and 200 to the rest, and
// counts the requests.
func serverErrorOnce(t *testing.T) (*Client, *atomic.Int32) {
	t.Helper()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(`{"errorMessages":["bad gateway"]}`)) //nolint:errcheck
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok": true}`)) //nolint:errcheck
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	return client, &attempts
}

// TestServerErrorRetry retries a server error for an idempotent request and
// returns it at once for a POST or PATCH, unless the request is marked
// Idempotent.
func TestServerErrorRetry(t *testing.T) {
	tests := []struct {
		method       string
		opts         []RequestOption
		wantAttempts int32
		wantStatus   int
	}{
		{method: http.MethodGet, wantAttempts: 2, wantStatus: http.StatusOK},
		{method: http.MethodPut, wantAttempts: 2, wantStatus: http.StatusOK},
		{method: http.MethodDelete, wantAttempts: 2, wantStatus: http.StatusOK},
		{method: http.MethodPost, wantAttempts: 1, wantStatus: http.StatusBadGateway},
		{method: http.MethodPatch, wantAttempts: 1, wantStatus: http.StatusBadGateway},
		{method: http.MethodPost, opts: []RequestOption{Idempotent()}, wantAttempts: 2, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		name := tt.method
		if len(tt.opts) > 0 {
			name += " idempotent"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, attempts := serverErrorOnce(t)

			resp, err := client.Do(context.Background(), tt.method, "/test", []byte(`{}`), tt.opts...)
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			defer resp.Body.Close()

			if got := attempts.Load(); got != tt.wantAttempts {
				t.Errorf("attempts = %d, want %d", got, tt.wantAttempts)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

// TestServerErrorRetriesRunOut returns a *ServerError with the last answer's
// status and body when an idempotent request gets a server error on every
// attempt.
func TestServerErrorRetriesRunOut(t *testing.T) {
	noBackoff(t)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"errorMessages":["unavailable"]}`)) //nolint:errcheck
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	resp, err := client.Do(context.Background(), http.MethodDelete, "/priority/1", nil)
	if resp != nil {
		resp.Body.Close()
		t.Errorf("got a response, want none")
	}
	var serverErr *ServerError
	if !errors.As(err, &serverErr) {
		t.Fatalf("error = %v, want a *ServerError", err)
	}
	if serverErr.StatusCode != http.StatusServiceUnavailable || serverErr.Body != `{"errorMessages":["unavailable"]}` ||
		serverErr.Retries != maxRetries {
		t.Errorf("ServerError = %+v, want 503, Jira's answer and %d retries", serverErr, maxRetries)
	}
	if want := "server error (HTTP 503) after 5 retries: {\"errorMessages\":[\"unavailable\"]}"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if got := attempts.Load(); got != maxRetries+1 {
		t.Errorf("attempts = %d, want %d", got, maxRetries+1)
	}
}

// TestPostServerError fails a POST that ends in a server error, with Jira's
// answer, without sending it again. Marked Idempotent, the POST is retried.
func TestPostServerError(t *testing.T) {
	t.Run("not retried", func(t *testing.T) {
		t.Parallel()
		client, attempts := serverErrorOnce(t)

		err := client.Post(context.Background(), "/create", map[string]string{"name": "x"}, nil)
		if err == nil || !strings.Contains(err.Error(), "POST /create: unexpected status 502") ||
			!strings.Contains(err.Error(), "bad gateway") {
			t.Errorf("error = %v, want the 502 with Jira's message", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Errorf("attempts = %d, want 1", got)
		}
	})

	t.Run("idempotent", func(t *testing.T) {
		t.Parallel()
		client, attempts := serverErrorOnce(t)

		status, err := client.PostWithStatus(context.Background(), "/read", map[string]string{}, nil, Idempotent())
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if status != http.StatusOK {
			t.Errorf("status = %d, want 200", status)
		}
		if got := attempts.Load(); got != 2 {
			t.Errorf("attempts = %d, want 2", got)
		}
	})
}

// TestNoRedirect checks that a request sent with NoRedirect gets the redirect
// itself, and that other requests still follow it.
func TestNoRedirect(t *testing.T) {
	var taskReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/task/1" {
			taskReads.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Location", "/task/1")
		w.WriteHeader(http.StatusSeeOther)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	resp, err := client.Do(context.Background(), http.MethodPost, "/update", []byte(`{}`), NoRedirect())
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/task/1" {
		t.Errorf("got HTTP %d with Location %q, want 303 with /task/1", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := taskReads.Load(); got != 0 {
		t.Errorf("task reads = %d, want 0", got)
	}

	resp, err = client.Do(context.Background(), http.MethodPost, "/update", []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("got HTTP %d, want 200 from the followed redirect", resp.StatusCode)
	}
	if got := taskReads.Load(); got != 1 {
		t.Errorf("task reads = %d, want 1", got)
	}
}

// noBackoff makes Do send its retries at once and records the attempt number
// of each wait. It replaces a package variable, so a test that uses it must
// not run in parallel.
func noBackoff(t *testing.T) *[]int {
	t.Helper()
	var waits []int
	saved := backoff
	backoff = func(attempt int) time.Duration {
		waits = append(waits, attempt)
		return 0
	}
	t.Cleanup(func() { backoff = saved })
	return &waits
}

const lockConflictBody = `{"errorMessages":["Failed to acquire lock"],"errors":{}}`

// migrationConflictBody is Jira's 409 for a change that moves issues while
// another change is moving issues on the site.
const migrationConflictBody = `{"errorMessages":["An existing migration is currently in progress."],"errors":{}}`

// taskConflictBody is Jira's 409 for a change that starts a task, such as a
// project's workflow scheme switch, while another task runs on the site.
const taskConflictBody = `{"errorMessages":["Another task is currently running, please try again later."],"errors":{"conflictingTaskId":"11977"}}`

// unnamedTaskConflictBody is the same 409 without the running task's ID.
const unnamedTaskConflictBody = `{"errorMessages":["Another task is currently running, please try again later."],"errors":{}}`

// conflictServer answers 409 with conflictBody to the first conflicts
// requests and 200 to the rest. It checks that every request carries
// wantBody, and counts the requests.
func conflictServer(t *testing.T, conflictBody string, conflicts int32, wantBody string) (*Client, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != wantBody {
			t.Errorf("request body = %q, want %q", body, wantBody)
		}
		if requests.Add(1) <= conflicts {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(conflictBody)) //nolint:errcheck
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok": true}`)) //nolint:errcheck
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	return client, &requests
}

// TestLockConflictRetry retries Jira's 409 "Failed to acquire lock", its 409
// for a migration in progress and its 409 for another task running that does
// not name the task, whatever the method, a POST or PATCH included, and
// returns the response of the retry.
func TestLockConflictRetry(t *testing.T) {
	bodies := map[string]string{"lock": lockConflictBody, "migration": migrationConflictBody, "task": unnamedTaskConflictBody}
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		for name, body := range bodies {
			t.Run(method+" "+name, func(t *testing.T) {
				waits := noBackoff(t)
				client, requests := conflictServer(t, body, 1, `{"name":"x"}`)

				resp, err := client.Do(context.Background(), method, "/statuses", []byte(`{"name":"x"}`))
				if err != nil {
					t.Fatalf("unexpected error: %s", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != http.StatusOK {
					t.Errorf("status = %d, want 200", resp.StatusCode)
				}
				if got := requests.Load(); got != 2 {
					t.Errorf("requests = %d, want 2", got)
				}
				if !slices.Equal(*waits, []int{0}) {
					t.Errorf("backoff attempts = %v, want [0]", *waits)
				}
			})
		}
	}
}

// TestOtherConflictNotRetried returns any other 409 at once, with Jira's
// answer in the error.
func TestOtherConflictNotRetried(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "other message", body: `{"errorMessages":["The workflow scheme has changed."],"errors":{}}`},
		{name: "empty body", body: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			waits := noBackoff(t)
			client, requests := conflictServer(t, tt.body, 1, `{"name":"x"}`)

			err := client.Post(context.Background(), "/update", map[string]string{"name": "x"}, nil)
			if err == nil || !strings.Contains(err.Error(), "POST /update: unexpected status 409: "+tt.body) {
				t.Errorf("error = %v, want the 409 with Jira's answer %q", err, tt.body)
			}
			if got := requests.Load(); got != 1 {
				t.Errorf("requests = %d, want 1", got)
			}
			if len(*waits) != 0 {
				t.Errorf("backoff attempts = %v, want none", *waits)
			}
		})
	}
}

// TestLockConflictRetriesRunOut stops after maxRetries retries of a lock
// conflict that does not clear, and fails with Jira's answer.
func TestLockConflictRetriesRunOut(t *testing.T) {
	waits := noBackoff(t)
	client, requests := conflictServer(t, lockConflictBody, maxRetries+1, `{"name":"x"}`)

	err := client.Post(context.Background(), "/statuses", map[string]string{"name": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "POST /statuses: unexpected status 409: "+lockConflictBody) {
		t.Errorf("error = %v, want the 409 with Jira's answer", err)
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
}
