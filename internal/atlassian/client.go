package atlassian

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	maxRetries           = 5
	baseDelay            = 1 * time.Second
	maxRetryDelay        = 30 * time.Second
	maxRetryAfterSeconds = 60
	// maxConflictTasks is how many tasks named by Jira's 409s Do waits for
	// before it goes back to its usual retries. Terraform changes 10
	// resources at once by default, so a request can find 9 others' tasks
	// ahead of it.
	maxConflictTasks = 10
)

// lockConflictMessages are the error messages of Jira's 409s for a change
// refused because another one was in progress: a configuration change that
// could not get its lock; a change that moves issues while another change is
// moving issues on the site; and a change that starts a task, such as a
// project's workflow scheme switch, while another task runs, which Jira
// answers with the other task's ID in conflictingTaskId. Jira applied nothing
// in any of these cases.
var lockConflictMessages = []string{
	"Failed to acquire lock",
	"An existing migration is currently in progress",
	"Another task is currently running",
}

// backoff returns how long Do waits before it sends a request again after a
// server error or a lock conflict. Tests replace it so they do not wait.
var backoff = exponentialBackoff

// ServerError is the error Do returns when a request it retries on server
// errors gets one on its last attempt too. It keeps that answer's status and
// body, since Jira may have applied the request before it failed.
type ServerError struct {
	StatusCode int
	Body       string
	Retries    int
}

func (e *ServerError) Error() string {
	msg := fmt.Sprintf("server error (HTTP %d) after %d retries", e.StatusCode, e.Retries)
	if e.Body != "" {
		msg += ": " + e.Body
	}
	return msg
}

// DefaultAPIGatewayURL is the base URL of Atlassian's API gateway, which
// serves the APIs that a site does not serve itself, such as the automation
// rule API.
const DefaultAPIGatewayURL = "https://api.atlassian.com"

// Client is the Atlassian Cloud API client.
type Client struct {
	baseURL    string
	user       string
	token      string
	version    string
	httpClient *http.Client
	// gatewayURL is the base URL of Atlassian's API gateway.
	gatewayURL string
	// gateway holds what the client learns about the site for the gateway's
	// APIs. A client made by Automation shares it with the site's client.
	gateway *gatewayState
	// alwaysJSON makes every request say Content-Type: application/json,
	// even one without a body.
	alwaysJSON bool
}

// ClientConfig holds the configuration for creating a new Client.
type ClientConfig struct {
	URL     string
	User    string
	Token   string
	Version string
	// APIGatewayURL is the base URL of Atlassian's API gateway. Falls back to
	// the ATLASSIAN_API_GATEWAY_URL env var, then to DefaultAPIGatewayURL.
	APIGatewayURL string
	// ResponseHeaderTimeout is how long to wait for response headers before
	// cancelling the request. Defaults to 30s. Set a shorter value in tests.
	ResponseHeaderTimeout time.Duration
}

// NewClient creates a new Atlassian API client.
// Explicit config values take precedence over environment variables.
func NewClient(config ClientConfig) (*Client, error) {
	u := config.URL
	if u == "" {
		u = os.Getenv("ATLASSIAN_URL")
	}

	user := config.User
	if user == "" {
		user = os.Getenv("ATLASSIAN_USER")
	}

	token := config.Token
	if token == "" {
		token = os.Getenv("ATLASSIAN_TOKEN")
	}

	if u == "" {
		return nil, fmt.Errorf("atlassian URL is required (set url in provider config or ATLASSIAN_URL env var)")
	}
	if user == "" {
		return nil, fmt.Errorf("atlassian user is required (set user in provider config or ATLASSIAN_USER env var)")
	}
	if token == "" {
		return nil, fmt.Errorf("atlassian token is required (set token in provider config or ATLASSIAN_TOKEN env var)")
	}

	baseURL := strings.TrimRight(u, "/")

	gatewayURL := config.APIGatewayURL
	if gatewayURL == "" {
		gatewayURL = os.Getenv("ATLASSIAN_API_GATEWAY_URL")
	}
	if gatewayURL == "" {
		gatewayURL = DefaultAPIGatewayURL
	}

	responseHeaderTimeout := 30 * time.Second
	if config.ResponseHeaderTimeout > 0 {
		responseHeaderTimeout = config.ResponseHeaderTimeout
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = responseHeaderTimeout

	return &Client{
		baseURL: baseURL,
		user:    user,
		token:   token,
		version: config.Version,
		httpClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
		gatewayURL: strings.TrimRight(gatewayURL, "/"),
		gateway:    &gatewayState{},
	}, nil
}

// BaseURL returns the base URL of the Atlassian instance.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// QueryEscape escapes a string for use in URL query parameters.
func QueryEscape(s string) string {
	return url.QueryEscape(s)
}

// PathEscape escapes a string for use in URL path segments.
// Unlike QueryEscape, this encodes spaces as %20 instead of +.
func PathEscape(s string) string {
	return url.PathEscape(s)
}

// newRequest creates a new HTTP request with authentication and standard headers.
func (c *Client) newRequest(ctx context.Context, method, path string, body *bytes.Reader) (*http.Request, error) {
	u := c.baseURL + path

	var req *http.Request
	var err error
	if body != nil {
		req, err = http.NewRequestWithContext(ctx, method, u, body)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, u, nil)
	}
	if err != nil {
		return nil, err
	}

	req.SetBasicAuth(c.user, c.token)
	req.Header.Set("User-Agent", fmt.Sprintf("terraform-provider-atlassian/%s", c.version))
	req.Header.Set("Accept", "application/json")

	if body != nil || c.alwaysJSON {
		req.Header.Set("Content-Type", "application/json")
	}

	return req, nil
}

// RequestOption changes how the client sends one request.
type RequestOption func(*requestOptions)

type requestOptions struct {
	idempotent bool
	noRedirect bool
}

// Idempotent marks a request as safe to send more than once, so the client
// retries it after a server error. Use it for a POST that only reads or
// checks, such as Jira's bulk reads and validations. GET, HEAD, PUT, DELETE
// and OPTIONS requests are idempotent already.
func Idempotent() RequestOption {
	return func(o *requestOptions) { o.idempotent = true }
}

// NoRedirect makes Do return a redirect (3xx) as it is, instead of following
// it. Use it for a POST that Jira redirects to a task. Do retries the request
// it sent, so if it followed the redirect and the task read were rate
// limited, it would send the POST again.
func NoRedirect() RequestOption {
	return func(o *requestOptions) { o.noRedirect = true }
}

// stopAtRedirect is the CheckRedirect of a client that does not follow redirects.
func stopAtRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// idempotentMethod reports whether sending a request with the method twice
// has the same effect as sending it once.
func idempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	}
	return false
}

// lockConflict reports whether resp is one of Jira's 409s for a change that
// waits on another, as lockConflictMessages lists them. It also returns the ID
// of the task the change waits on, or "" when Jira does not name one. It reads
// the body of a 409 and puts a copy back, so the caller can still read Jira's
// message.
func lockConflict(resp *http.Response) (conflict bool, taskID string) {
	if resp.StatusCode != http.StatusConflict {
		return false, ""
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return false, ""
	}

	var jiraError struct {
		ErrorMessages []string        `json:"errorMessages"`
		Errors        json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &jiraError); err != nil {
		return false, ""
	}
	for _, message := range jiraError.ErrorMessages {
		for _, known := range lockConflictMessages {
			if strings.Contains(message, known) {
				var details struct {
					ConflictingTaskID string `json:"conflictingTaskId"`
				}
				// Without a task ID that can be read, Do backs off instead.
				_ = json.Unmarshal(jiraError.Errors, &details)
				return true, details.ConflictingTaskID
			}
		}
	}
	return false, ""
}

// droppedConnection reports whether err means the connection broke while
// the request or its response was on the way: the server or a proxy reset
// or closed it, or a write hit a closed one. Sending the request again can
// get past it. An unknown host, a refused connection, a bad certificate or
// a timeout is not a dropped connection, so a misconfigured URL fails at
// once rather than after every retry.
func droppedConnection(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// Do executes an HTTP request. It retries a rate-limited request (429)
// whatever its method, because the server did not process it. It retries a
// server error (5xx) only for an idempotent request: the server may have
// applied a POST or PATCH before it failed, and sending it again could, for
// example, create something twice. For any other request, Do returns the
// server error's response. When an idempotent request still gets a server
// error on its last attempt, Do returns a *ServerError. It retries Jira's 409
// for a change that waits on another, such as "Failed to acquire lock",
// whatever its method, because Jira applied nothing; after the last retry it
// returns that 409's response. When the 409 names the task it waits on, Do
// waits for that task to end, as long as WaitForTask would, before it sends
// the request again, and does not count that as a retry.
// Any other 409 is returned at once. It retries a dropped connection, while
// sending the request or reading the response, for an idempotent request
// only, for the same reason as a server error; to see a drop while the
// response is read, it reads the body of an idempotent request's response
// before it returns. The body parameter uses bytes.NewReader so it can be
// replayed on retries.
func (c *Client) Do(ctx context.Context, method, path string, body []byte, opts ...RequestOption) (*http.Response, error) {
	var options requestOptions
	for _, opt := range opts {
		opt(&options)
	}
	retryServerErrors := options.idempotent || idempotentMethod(method)
	httpClient := c.httpClient
	if options.noRedirect {
		noRedirect := *c.httpClient
		noRedirect.CheckRedirect = stopAtRedirect
		httpClient = &noRedirect
	}

	var bodyReader *bytes.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	// The tasks named by 409s that Do has waited for.
	waitedTasks := map[string]bool{}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		// Reset body reader position for retries
		if bodyReader != nil {
			_, _ = bodyReader.Seek(0, io.SeekStart)
		}

		req, err := c.newRequest(ctx, method, path, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			if retryServerErrors && attempt < maxRetries && ctx.Err() == nil && droppedConnection(err) {
				if err := sleepWithContext(ctx, backoff(attempt)); err != nil {
					return nil, err
				}
				continue
			}
			return nil, fmt.Errorf("executing request: %w", err)
		}

		// Rate limited
		if resp.StatusCode == http.StatusTooManyRequests {
			_ = resp.Body.Close()
			if attempt == maxRetries {
				return nil, fmt.Errorf("rate limited after %d retries", maxRetries)
			}
			delay := parseRetryAfter(resp.Header.Get("Retry-After"))
			if err := sleepWithContext(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}

		// Server error — retry an idempotent request with exponential backoff
		if resp.StatusCode >= 500 && retryServerErrors {
			if attempt == maxRetries {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				return nil, &ServerError{StatusCode: resp.StatusCode, Body: string(raw), Retries: maxRetries}
			}
			_ = resp.Body.Close()
			delay := backoff(attempt)
			if err := sleepWithContext(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}

		// Lock conflict — retry any request, once the task Jira names has
		// ended, or else with exponential backoff
		conflict, taskID := lockConflict(resp)
		if conflict && taskID != "" && !waitedTasks[taskID] && len(waitedTasks) < maxConflictTasks {
			waitedTasks[taskID] = true
			// How the other task ended does not matter here. When it cannot
			// be read or does not end in time, the usual retries follow.
			_, err := c.waitForTaskEnd(ctx, taskID)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				attempt--
				continue
			}
		}
		if conflict && attempt < maxRetries {
			_ = resp.Body.Close()
			if err := sleepWithContext(ctx, backoff(attempt)); err != nil {
				return nil, err
			}
			continue
		}

		// Read an idempotent request's response here, so a connection
		// dropped while the body arrives is retried like one dropped
		// before the response.
		if retryServerErrors {
			raw, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				if attempt < maxRetries && ctx.Err() == nil && droppedConnection(err) {
					if err := sleepWithContext(ctx, backoff(attempt)); err != nil {
						return nil, err
					}
					continue
				}
				return nil, fmt.Errorf("reading response: %w", err)
			}
			resp.Body = io.NopCloser(bytes.NewReader(raw))
		}

		return resp, nil
	}

	return nil, fmt.Errorf("request failed after %d retries", maxRetries)
}

// Get performs a GET request and decodes the JSON response into v.
func (c *Client) Get(ctx context.Context, path string, v interface{}) error {
	resp, err := c.Do(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("GET %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	return json.NewDecoder(resp.Body).Decode(v)
}

// GetWithStatus performs a GET request and returns the status code.
// On 404, returns (404, nil) — the caller decides whether to remove state.
func (c *Client) GetWithStatus(ctx context.Context, path string, v interface{}) (int, error) {
	resp, err := c.Do(ctx, "GET", path, nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return http.StatusNotFound, nil
	}

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, fmt.Errorf("GET %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return resp.StatusCode, err
	}

	return resp.StatusCode, nil
}

// Post performs a POST request with a JSON body and decodes the response into v.
// It retries a server error only when opts include Idempotent.
func (c *Client) Post(ctx context.Context, path string, body interface{}, v interface{}, opts ...RequestOption) error {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}

	resp, err := c.Do(ctx, "POST", path, jsonBody, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("POST %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	if v != nil {
		return json.NewDecoder(resp.Body).Decode(v)
	}

	return nil
}

// PostWithStatus performs a POST request with a JSON body and returns the status code.
// On 404, returns (404, nil), like GetWithStatus. Jira's bulk reads are POSTs
// and answer 404 when nothing matches. It retries a server error only when
// opts include Idempotent.
func (c *Client) PostWithStatus(ctx context.Context, path string, body interface{}, v interface{}, opts ...RequestOption) (int, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("marshaling request body: %w", err)
	}

	resp, err := c.Do(ctx, "POST", path, jsonBody, opts...)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return http.StatusNotFound, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, fmt.Errorf("POST %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	if v != nil {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			return resp.StatusCode, err
		}
	}

	return resp.StatusCode, nil
}

// Put performs a PUT request with a JSON body and decodes the response into v.
func (c *Client) Put(ctx context.Context, path string, body interface{}, v interface{}) error {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}

	resp, err := c.Do(ctx, "PUT", path, jsonBody)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("PUT %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	if v != nil {
		return json.NewDecoder(resp.Body).Decode(v)
	}

	return nil
}

// Patch performs a PATCH request with a JSON body and decodes the response into v.
// It retries a server error only when opts include Idempotent.
func (c *Client) Patch(ctx context.Context, path string, body interface{}, v interface{}, opts ...RequestOption) error {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}

	resp, err := c.Do(ctx, "PATCH", path, jsonBody, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("PATCH %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	if v != nil {
		return json.NewDecoder(resp.Body).Decode(v)
	}

	return nil
}

// Delete performs a DELETE request.
func (c *Client) Delete(ctx context.Context, path string) error {
	resp, err := c.Do(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("DELETE %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	return nil
}

// DeleteWithStatus performs a DELETE request and returns the HTTP status code.
// On 404, returns (404, nil) — the caller decides how to handle it.
func (c *Client) DeleteWithStatus(ctx context.Context, path string) (int, error) {
	resp, err := c.Do(ctx, "DELETE", path, nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return http.StatusNotFound, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, fmt.Errorf("DELETE %s: unexpected status %d: %s", path, resp.StatusCode, string(bodyBytes))
	}

	return resp.StatusCode, nil
}

// parseRetryAfter parses the Retry-After header value as seconds.
// Returns baseDelay if the header cannot be parsed.
// Caps the value at maxRetryAfterSeconds to prevent multi-minute sleeps.
func parseRetryAfter(header string) time.Duration {
	if header == "" {
		return baseDelay
	}

	seconds, err := strconv.Atoi(header)
	if err != nil || seconds <= 0 {
		return baseDelay
	}

	if seconds > maxRetryAfterSeconds {
		seconds = maxRetryAfterSeconds
	}

	return time.Duration(seconds) * time.Second
}

// sleepWithContext sleeps for d or until ctx is cancelled, whichever comes first.
// Returns ctx.Err() if the context is cancelled before the sleep completes.
func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// exponentialBackoff calculates the delay for a given retry attempt with jitter
// to prevent thundering herd on rate limits.
func exponentialBackoff(attempt int) time.Duration {
	delay := time.Duration(math.Pow(2, float64(attempt))) * baseDelay
	jitter := 0.5 + rand.Float64()*0.5 // 0.5 to 1.0
	delay = time.Duration(float64(delay) * 2 * jitter)
	if delay > maxRetryDelay {
		delay = maxRetryDelay
	}
	return delay
}
