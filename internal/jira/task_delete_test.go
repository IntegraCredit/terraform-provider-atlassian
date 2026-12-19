package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// newTestClient returns a client for the server.
func newTestClient(t *testing.T, server *httptest.Server) *atlassian.Client {
	t.Helper()
	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: server.URL, User: "test@test.com", Token: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// TestDeleteWithTask waits for the task Jira names in its answer or in the
// Location of its 303, does not follow the redirect, and reports what Jira
// refused or the task that failed.
func TestDeleteWithTask(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		location   string
		body       string
		taskStatus string
		wantStatus int
		wantTask   bool
		wantErr    string
	}{
		{name: "task in the body", status: http.StatusSeeOther, location: "/rest/api/3/task/7",
			body: `{"id":"7","status":"ENQUEUED"}`, taskStatus: "COMPLETE", wantStatus: http.StatusSeeOther, wantTask: true},
		{name: "task in the Location only", status: http.StatusSeeOther,
			location: "https://example.atlassian.net/rest/api/3/task/7", taskStatus: "COMPLETE",
			wantStatus: http.StatusSeeOther, wantTask: true},
		{name: "unnamed task", status: http.StatusSeeOther, wantStatus: http.StatusSeeOther,
			wantErr: "started a task that Jira did not name"},
		{name: "no task", status: http.StatusNoContent, wantStatus: http.StatusNoContent},
		{name: "already deleted", status: http.StatusNotFound, body: `{"errorMessages":["gone"]}`,
			wantStatus: http.StatusNotFound},
		{name: "refused", status: http.StatusConflict, body: `{"errorMessages":["The priority is in use."]}`,
			wantStatus: http.StatusConflict, wantErr: "the delete was refused (HTTP 409): {\"errorMessages\":[\"The priority is in use.\"]}"},
		{name: "failed task", status: http.StatusSeeOther, body: `{"id":"7"}`, taskStatus: "FAILED",
			wantStatus: http.StatusSeeOther, wantTask: true, wantErr: "waiting for the delete: task 7 ended with status FAILED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var deletes, taskReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/priority/10100":
					deletes.Add(1)
					if tc.location != "" {
						w.Header().Set("Location", tc.location)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/7":
					taskReads.Add(1)
					_, _ = w.Write([]byte(`{"id":"7","status":"` + tc.taskStatus + `"}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			status, err := deleteWithTask(context.Background(), newTestClient(t, server), "/rest/api/3/priority/10100", "the delete")
			if status != tc.wantStatus {
				t.Errorf("status = %d, want %d", status, tc.wantStatus)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %s", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("error = %v, want one with %q", err, tc.wantErr)
			}
			if got := deletes.Load(); got != 1 {
				t.Errorf("sent %d deletes, want 1", got)
			}
			// One read of the task: the client does not follow the 303.
			if got, want := taskReads.Load(), map[bool]int32{true: 1}[tc.wantTask]; got != want {
				t.Errorf("read the task %d times, want %d", got, want)
			}
		})
	}
}
