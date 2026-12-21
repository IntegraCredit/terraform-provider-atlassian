package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProjectCreateJira is a fake of what createProject uses: the project
// create, whose task fails failedCreates times, and the lookup of key ABC.
type fakeProjectCreateJira struct {
	t  *testing.T
	mu sync.Mutex
	// failedCreates is how many creates Jira answers with createFailure
	// before it creates the project.
	failedCreates int
	createFailure string
	// createStatus is the status of those answers, 500 when unset.
	createStatus int
	// exists makes the lookup find a project after a failed create.
	exists        bool
	creates, gets int
}

func (f *fakeProjectCreateJira) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/project":
		f.creates++
		if f.failedCreates > 0 {
			f.failedCreates--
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
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/project/ABC":
		f.gets++
		if !f.exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["No project could be found with key 'ABC'."],"errors":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"10002","key":"ABC","name":"Half made"}`))
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestCreateProject sends the create again when Jira's create task failed and
// Jira has no project with the key, and fails at once otherwise.
func TestCreateProject(t *testing.T) {
	delay := projectCreateRetryDelay
	projectCreateRetryDelay = time.Millisecond
	t.Cleanup(func() { projectCreateRetryDelay = delay })

	const taskFailed = `{"message":"Failed to create Project from async task: 57ee59b1, cause: FAILED, failing stage: null ","status-code":500,"stack-trace":""}`
	cases := []struct {
		name          string
		failedCreates int
		createFailure string
		createStatus  int
		exists        bool
		wantCreates   int
		wantGets      int
		wantErr       string
	}{
		{name: "created", wantCreates: 1},
		{name: "task failed twice", failedCreates: 2, createFailure: taskFailed, wantCreates: 3, wantGets: 2},
		{name: "task always fails", failedCreates: 100, createFailure: taskFailed, wantCreates: 4, wantGets: 4,
			wantErr: "(sent the create 4 times)"},
		{name: "task failed and left a project", failedCreates: 1, createFailure: taskFailed, exists: true,
			wantCreates: 1, wantGets: 1, wantErr: "Jira now has a project with key ABC (ID 10002)"},
		{name: "another server error", failedCreates: 1, createFailure: `{"message":"Something else"}`,
			wantCreates: 1, wantErr: "unexpected status 500"},
		{name: "not found", failedCreates: 1, createStatus: http.StatusNotFound,
			createFailure: `{"errorMessages":["Not found"]}`, wantCreates: 1, wantErr: "unexpected status 404"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeProjectCreateJira{t: t, failedCreates: tc.failedCreates, createFailure: tc.createFailure,
				createStatus: tc.createStatus, exists: tc.exists}
			server := httptest.NewServer(http.HandlerFunc(fake.serve))
			defer server.Close()

			result, err := createProject(context.Background(), newTestClient(t, server),
				jiraProjectWriteRequest{Key: "ABC", Name: "Test", ProjectTypeKey: "software", LeadAccountID: "lead"})
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("createProject: %s", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("createProject error = %v, want one containing %q", err, tc.wantErr)
			case tc.wantErr == "" && (result.ID.String() != "10001" || result.Key != "ABC"):
				t.Errorf("createProject = ID %s, key %s, want 10001 and ABC", result.ID, result.Key)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.creates != tc.wantCreates || fake.gets != tc.wantGets {
				t.Errorf("%d creates and %d lookups, want %d and %d", fake.creates, fake.gets, tc.wantCreates, tc.wantGets)
			}
		})
	}
}
