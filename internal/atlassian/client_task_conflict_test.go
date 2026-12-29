package atlassian

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// taskConflictServer refuses each POST /switch with the 409 that names the
// next task of tasks, and accepts it once there are none left. task answers
// the reads of a task. The returned function lists the requests so far.
func taskConflictServer(t *testing.T, tasks []string, task http.HandlerFunc) (*Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/task/") {
			task(w, r)
			return
		}
		if body, _ := io.ReadAll(r.Body); r.Method != http.MethodPost || r.URL.Path != "/switch" || string(body) != `{"a":1}` {
			t.Errorf("unexpected request %s %s with body %q", r.Method, r.URL.Path, body)
		}
		if len(tasks) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, `{"errorMessages":["Another task is currently running, please try again later."],"errors":{"conflictingTaskId":%q}}`, tasks[0]) //nolint:errcheck
		tasks = tasks[1:]
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(ClientConfig{URL: server.URL, User: "user@example.com", Token: "token", Version: "test"})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}
}

func postSwitch(t *testing.T, client *Client) int {
	t.Helper()
	resp, err := client.Do(context.Background(), http.MethodPost, "/switch", []byte(`{"a":1}`))
	if err != nil {
		t.Fatalf("Do: %s", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// taskStatus answers every task read with the status.
func taskStatus(status string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"status":%q}`, status) //nolint:errcheck
	}
}

// TestTaskConflict_WaitsForNamedTask polls the task that the 409 names until
// it ends, however it ends, and then sends the request again without a backoff.
func TestTaskConflict_WaitsForNamedTask(t *testing.T) {
	for _, end := range []string{"COMPLETE", "FAILED"} {
		t.Run(end, func(t *testing.T) {
			shortTaskPolls(t)
			waits := noBackoff(t)
			statuses := []string{"ENQUEUED", "RUNNING", end}
			client, requests := taskConflictServer(t, []string{"11977"}, func(w http.ResponseWriter, r *http.Request) {
				taskStatus(statuses[0])(w, r)
				statuses = statuses[1:]
			})

			if status := postSwitch(t, client); status != http.StatusNoContent {
				t.Errorf("status = %d, want 204", status)
			}
			poll := "GET /rest/api/3/task/11977"
			if want := []string{"POST /switch", poll, poll, poll, "POST /switch"}; !slices.Equal(requests(), want) {
				t.Errorf("requests = %v, want %v", requests(), want)
			}
			if len(*waits) != 0 {
				t.Errorf("backoff attempts = %v, want none", *waits)
			}
		})
	}
}

// TestTaskConflict_WaitsForEachTask gets through more tasks than there are
// retries, as when Terraform switches many projects at once.
func TestTaskConflict_WaitsForEachTask(t *testing.T) {
	shortTaskPolls(t)
	waits := noBackoff(t)
	var tasks []string
	for i := range maxRetries + 3 {
		tasks = append(tasks, fmt.Sprint(100+i))
	}
	client, _ := taskConflictServer(t, tasks, taskStatus("COMPLETE"))

	if status := postSwitch(t, client); status != http.StatusNoContent {
		t.Errorf("status = %d, want 204", status)
	}
	if len(*waits) != 0 {
		t.Errorf("backoff attempts = %v, want none", *waits)
	}
}

// TestTaskConflict_SameTaskBacksOff waits for a task once. When Jira still
// names it after it ended, the usual retries follow, and then the 409.
func TestTaskConflict_SameTaskBacksOff(t *testing.T) {
	shortTaskPolls(t)
	waits := noBackoff(t)
	client, requests := taskConflictServer(t, slices.Repeat([]string{"11977"}, 20), taskStatus("COMPLETE"))

	if status := postSwitch(t, client); status != http.StatusConflict {
		t.Errorf("status = %d, want 409", status)
	}
	if len(*waits) != maxRetries {
		t.Errorf("backoff attempts = %v, want %d", *waits, maxRetries)
	}
	if polls := len(requests()) - (maxRetries + 2); polls != 1 {
		t.Errorf("requests = %v, want one task read", requests())
	}
}

// TestTaskConflict_StopsWaitingForNewTasks waits for at most maxConflictTasks
// tasks before the usual retries.
func TestTaskConflict_StopsWaitingForNewTasks(t *testing.T) {
	shortTaskPolls(t)
	waits := noBackoff(t)
	var tasks []string
	for i := range 50 {
		tasks = append(tasks, fmt.Sprint(100+i))
	}
	client, _ := taskConflictServer(t, tasks, taskStatus("COMPLETE"))

	if status := postSwitch(t, client); status != http.StatusConflict {
		t.Errorf("status = %d, want 409", status)
	}
	if len(*waits) != maxRetries {
		t.Errorf("backoff attempts = %v, want %d", *waits, maxRetries)
	}
}

// TestTaskConflict_UnreadableTask falls back to the usual retries when the
// task cannot be read.
func TestTaskConflict_UnreadableTask(t *testing.T) {
	waits := noBackoff(t)
	client, _ := taskConflictServer(t, []string{"11977"}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})

	if status := postSwitch(t, client); status != http.StatusNoContent {
		t.Errorf("status = %d, want 204", status)
	}
	if !slices.Equal(*waits, []int{0}) {
		t.Errorf("backoff attempts = %v, want [0]", *waits)
	}
}

// TestTaskConflict_ContextCancelled stops waiting when the context ends.
func TestTaskConflict_ContextCancelled(t *testing.T) {
	client, _ := taskConflictServer(t, []string{"11977"}, taskStatus("RUNNING"))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	if _, err := client.Do(ctx, http.MethodPost, "/switch", []byte(`{"a":1}`)); !errors.Is(err, context.DeadlineExceeded) { //nolint:bodyclose
		t.Errorf("err = %v, want deadline exceeded", err)
	}
}
