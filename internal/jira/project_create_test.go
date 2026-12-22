package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const projectTaskFailed = `{"message":"Failed to create Project from async task: 57ee59b1, cause: FAILED, failing stage: null ","status-code":500,"stack-trace":""}`

// leftProject is the project a failed create leaves for the request that
// TestCreateProject sends.
const leftProject = `{"id":"10002","key":"ABC","name":"Test","projectTypeKey":"software","lead":{"accountId":"lead"}}`

// fakeProjectCreateJira is a fake of what createProject uses. Like Jira, it
// refuses a create whose key a project has, one in the trash included.
type fakeProjectCreateJira struct {
	t  *testing.T
	mu sync.Mutex
	// failedCreates is how many creates Jira answers with createFailure
	// before it creates the project.
	failedCreates int
	createFailure string
	// createStatus is the status of those answers, 500 when unset.
	createStatus int
	// leaves is the project each failed create leaves, if any.
	leaves string
	// before is the status of the lookup before the first create, 404 when
	// unset.
	before int
	// search is the answer to the project search.
	search       string
	deleteStatus int

	project                string // the project that has the key now
	trashed                bool
	creates, gets, deletes int
}

func (f *fakeProjectCreateJira) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "POST /rest/api/3/project":
		f.creates++
		if f.project != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":{"projectKey":"A project with that key exists."}}`))
			return
		}
		if f.failedCreates > 0 {
			f.failedCreates--
			f.project = f.leaves
			status := f.createStatus
			if status == 0 {
				status = http.StatusInternalServerError
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(f.createFailure))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"self":"https://example.atlassian.net/rest/api/3/project/10001","id":10001,"key":"ABC"}`))
	case "GET /rest/api/3/project/ABC":
		f.gets++
		switch {
		case f.creates == 0 && f.before != 0:
			w.WriteHeader(f.before)
			_, _ = w.Write([]byte(`{}`))
		case f.project == "" || f.trashed:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["No project could be found with key 'ABC'."],"errors":{}}`))
		default:
			_, _ = w.Write([]byte(f.project))
		}
	case "GET /rest/api/3/project/search":
		if q := r.URL.Query(); q.Get("id") != "10002" || q.Get("expand") != "insight" {
			f.t.Errorf("project search query = %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(f.search))
	case "DELETE /rest/api/3/project/10002":
		f.deletes++
		if f.deleteStatus != 0 {
			w.WriteHeader(f.deleteStatus)
			return
		}
		if r.URL.Query().Get("enableUndo") == "false" {
			f.project = ""
		} else {
			f.trashed = true
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeProjectCreateJira) create(t *testing.T) (jiraProjectAPIResponse, error) {
	t.Helper()
	f.t = t
	delay := projectCreateRetryDelay
	projectCreateRetryDelay = time.Millisecond
	t.Cleanup(func() { projectCreateRetryDelay = delay })
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	return createProject(context.Background(), newTestClient(t, server),
		jiraProjectWriteRequest{Key: "ABC", Name: "Test", ProjectTypeKey: "software", LeadAccountID: "lead"})
}

// TestCreateProject sends the create again when Jira's create task failed,
// after deleting the empty project that the task may have left.
func TestCreateProject(t *testing.T) {
	const noIssues = `{"values":[{"id":"10002","key":"ABC","insight":{"totalIssueCount":0}}]}`
	cases := []struct {
		name        string
		fake        fakeProjectCreateJira
		wantCreates int
		wantGets    int
		wantDeletes int
		wantErr     string
	}{
		{name: "created", wantCreates: 1, wantGets: 1},
		{name: "task failed twice", fake: fakeProjectCreateJira{failedCreates: 2, createFailure: projectTaskFailed},
			wantCreates: 3, wantGets: 3},
		{name: "task always fails", fake: fakeProjectCreateJira{failedCreates: 100, createFailure: projectTaskFailed},
			wantCreates: 4, wantGets: 5, wantErr: "(sent the create 4 times)"},
		{name: "task failed twice and left a project each time",
			fake:        fakeProjectCreateJira{failedCreates: 2, createFailure: projectTaskFailed, leaves: leftProject, search: noIssues},
			wantCreates: 3, wantGets: 3, wantDeletes: 2},
		// The last failure is not followed by a create, so its project stays.
		{name: "task always fails and leaves a project",
			fake:        fakeProjectCreateJira{failedCreates: 100, createFailure: projectTaskFailed, leaves: leftProject, search: noIssues},
			wantCreates: 4, wantGets: 5, wantDeletes: 3, wantErr: "the create was sent 4 times"},
		{name: "left project cannot be deleted",
			fake: fakeProjectCreateJira{failedCreates: 1, createFailure: projectTaskFailed, leaves: leftProject, search: noIssues,
				deleteStatus: http.StatusForbidden},
			wantCreates: 1, wantGets: 2, wantDeletes: 1, wantErr: "deleting it: "},
		{name: "another server error", fake: fakeProjectCreateJira{failedCreates: 1, createFailure: `{"message":"Something else"}`},
			wantCreates: 1, wantGets: 1, wantErr: "unexpected status 500"},
		{name: "not found", fake: fakeProjectCreateJira{failedCreates: 1, createStatus: http.StatusNotFound,
			createFailure: `{"errorMessages":["Not found"]}`}, wantCreates: 1, wantGets: 1, wantErr: "unexpected status 404"},
	}
	for i := range cases {
		tc := &cases[i]
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.fake.create(t)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("createProject: %s", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("createProject error = %v, want one containing %q", err, tc.wantErr)
			case tc.wantErr == "" && (result.ID.String() != "10001" || result.Key != "ABC"):
				t.Errorf("createProject = ID %s, key %s, want 10001 and ABC", result.ID, result.Key)
			}
			if f := &tc.fake; f.creates != tc.wantCreates || f.gets != tc.wantGets || f.deletes != tc.wantDeletes {
				t.Errorf("%d creates, %d lookups and %d deletes, want %d, %d and %d", f.creates, f.gets, f.deletes,
					tc.wantCreates, tc.wantGets, tc.wantDeletes)
			}
		})
	}
}

// TestCreateProject_keepsLeftProject deletes nothing, and sends no other
// create, unless the project is certainly the failed create's and empty.
func TestCreateProject_keepsLeftProject(t *testing.T) {
	left := func(field string, value any) string {
		var p map[string]any
		if err := json.Unmarshal([]byte(leftProject), &p); err != nil {
			t.Fatal(err)
		}
		p[field] = value
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	search := func(value string) string { return fmt.Sprintf(`{"values":[%s]}`, value) }
	const (
		empty      = `{"id":"10002","insight":{"totalIssueCount":0}}`
		differs    = "differs from the configuration"
		notCounted = "the project search did not return its issue count"
		notFree    = "not known to be free"
	)
	cases := []struct {
		name, leaves, search string
		before               int
		wantErr              string
	}{
		{name: "key taken before", leaves: leftProject, search: search(empty), before: http.StatusOK, wantErr: notFree},
		{name: "key lookup failed before", leaves: leftProject, search: search(empty), before: http.StatusForbidden, wantErr: notFree},
		{name: "other key", leaves: left("key", "XYZ"), search: search(empty), wantErr: differs},
		{name: "other name", leaves: left("name", "Other"), search: search(empty), wantErr: differs},
		{name: "other type", leaves: left("projectTypeKey", "business"), search: search(empty), wantErr: differs},
		{name: "other lead", leaves: left("lead", map[string]any{"accountId": "other"}), search: search(empty), wantErr: differs},
		{name: "no lead", leaves: left("lead", nil), search: search(empty), wantErr: differs},
		{name: "no ID", leaves: left("id", nil), search: search(empty), wantErr: differs},
		{name: "has issues", leaves: leftProject, search: search(`{"id":"10002","insight":{"totalIssueCount":2}}`), wantErr: "it has 2 issues"},
		{name: "no issue count", leaves: leftProject, search: search(`{"id":"10002","insight":{}}`), wantErr: notCounted},
		{name: "no insight", leaves: leftProject, search: search(`{"id":"10002"}`), wantErr: notCounted},
		{name: "not in the search", leaves: leftProject, search: search(""), wantErr: notCounted},
		{name: "search returned another project", leaves: leftProject,
			search: search(`{"id":"10003","insight":{"totalIssueCount":0}}`), wantErr: notCounted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeProjectCreateJira{failedCreates: 1, createFailure: projectTaskFailed, leaves: tc.leaves,
				search: tc.search, before: tc.before}
			_, err := fake.create(t)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "import it or delete it") {
				t.Errorf("createProject error = %v, want one containing %q and what to do", err, tc.wantErr)
			}
			if fake.creates != 1 || fake.deletes != 0 {
				t.Errorf("%d creates and %d deletes, want 1 and 0", fake.creates, fake.deletes)
			}
		})
	}
}
