package jira

import (
	"bytes"
	"context"
	"encoding/json"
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

// fakePriorityJira is a fake of what deletePriority uses: priority 10100,
// the schemes that hold it, and the default priority scheme 1.
type fakePriorityJira struct {
	t      *testing.T
	mu     sync.Mutex
	exists bool
	// schemes hold priority 10100, as "ID name".
	schemes []string
	// defaultPriority is the default scheme's default priority.
	defaultPriority string
	// defaultPriorities are the priorities of the default scheme.
	defaultPriorities []string
	// needsMapping makes Jira ask for an "in" mapping for 10100.
	needsMapping bool
	// inUseDeletes is how many deletes of 10100 Jira refuses as still in use
	// before it accepts one.
	inUseDeletes int
	// writes are the requests that are not GETs, as "METHOD path body".
	writes []string
}

func (f *fakePriorityJira) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	body, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodGet {
		var compact bytes.Buffer
		if len(body) > 0 {
			_ = json.Compact(&compact, body)
		}
		f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+compact.String()))
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priority/search":
		if r.URL.Query().Get("id") != "10100" || r.URL.Query().Get("expand") != "schemes" {
			f.t.Errorf("priority search %s, want id=10100 and expand=schemes", r.URL.RawQuery)
		}
		if !f.exists {
			_, _ = w.Write([]byte(`{"isLast":true,"values":[]}`))
			return
		}
		var refs []string
		for _, scheme := range f.schemes {
			id, name, _ := strings.Cut(scheme, " ")
			refs = append(refs, fmt.Sprintf(`{"id":%q,"name":%q}`, id, name))
		}
		_, _ = fmt.Fprintf(w, `{"isLast":true,"values":[{"id":"10100","name":"Urgent","schemes":{"total":%d,"values":[%s]}}]}`,
			len(refs), strings.Join(refs, ","))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priorityscheme":
		if r.URL.Query().Get("onlyDefault") != "true" {
			f.t.Errorf("priority scheme list %s, want onlyDefault=true", r.URL.RawQuery)
		}
		_, _ = fmt.Fprintf(w, `{"isLast":true,"values":[{"id":1,"name":"Default priority scheme","defaultPriorityId":%q,"isDefault":true}]}`,
			f.defaultPriority)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priorityscheme/1/priorities":
		var refs []string
		for _, id := range f.defaultPriorities {
			refs = append(refs, fmt.Sprintf(`{"id":%q,"name":"P%s"}`, id, id))
		}
		_, _ = fmt.Fprintf(w, `{"isLast":true,"values":[%s]}`, strings.Join(refs, ","))

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/priorityscheme/mappings":
		var request map[string]interface{}
		_ = json.Unmarshal(body, &request)
		if request["priorities"] == nil || request["projects"] == nil {
			// Jira's NullPointerException.
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if f.needsMapping {
			_, _ = w.Write([]byte(`{"isLast":true,"values":[{"id":"10100","name":"Urgent"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"isLast":true,"values":[]}`))

	case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/priorityscheme/1":
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"task":{"id":"30"}}`))

	case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/priority/10100":
		if f.inUseDeletes > 0 {
			f.inUseDeletes--
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"errorMessages":["Priority is still in use."],"errors":{}}`))
			return
		}
		w.Header().Set("Location", "/rest/api/3/task/31")
		w.WriteHeader(http.StatusSeeOther)

	case r.Method == http.MethodGet && (r.URL.Path == "/rest/api/3/task/30" || r.URL.Path == "/rest/api/3/task/31"):
		_, _ = w.Write([]byte(`{"status":"COMPLETE"}`))

	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestDeletePriority takes the priority out of the default priority scheme
// before deleting it, with an "in" mapping only when Jira asks for one, and
// changes nothing when it cannot delete the priority. After moving the
// issues, it sends the delete again while Jira says the priority is in use.
func TestDeletePriority(t *testing.T) {
	timeout, poll := priorityInUseTimeout, priorityInUsePoll
	priorityInUseTimeout, priorityInUsePoll = 200*time.Millisecond, time.Millisecond
	t.Cleanup(func() { priorityInUseTimeout, priorityInUsePoll = timeout, poll })

	const (
		mappings    = `POST /rest/api/3/priorityscheme/mappings {"schemeId":1,"startAt":0,"maxResults":50,"priorities":{"add":[],"remove":[10100]},"projects":{"add":[]}}`
		deleteWrite = `DELETE /rest/api/3/priority/10100`
	)
	cases := []struct {
		name         string
		missing      bool
		schemes      []string
		defaultID    string
		needsMapping bool
		inUseDeletes int
		replaceWith  string
		wantWrites   []string
		// moreDeletes allows any number of deletes after wantWrites.
		moreDeletes bool
		wantErr     string
	}{
		{name: "not in Jira", missing: true},
		{name: "in no scheme", wantWrites: []string{deleteWrite}},
		{name: "issues get the default priority", schemes: []string{"1 Default priority scheme"}, needsMapping: true,
			wantWrites: []string{mappings,
				`PUT /rest/api/3/priorityscheme/1 {"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":3}}}`,
				deleteWrite}},
		{name: "issues get replace_with_id", schemes: []string{"1 Default priority scheme"}, needsMapping: true, replaceWith: "2",
			wantWrites: []string{mappings,
				`PUT /rest/api/3/priorityscheme/1 {"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":2}}}`,
				deleteWrite}},
		{name: "no mapping asked for", schemes: []string{"1 Default priority scheme"},
			wantWrites: []string{mappings,
				`PUT /rest/api/3/priorityscheme/1 {"priorities":{"remove":{"ids":[10100]}}}`,
				deleteWrite}},
		{name: "in use for a while after the move", schemes: []string{"1 Default priority scheme"}, needsMapping: true,
			inUseDeletes: 2,
			wantWrites: []string{mappings,
				`PUT /rest/api/3/priorityscheme/1 {"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":3}}}`,
				deleteWrite, deleteWrite, deleteWrite}},
		{name: "still in use after the wait", schemes: []string{"1 Default priority scheme"}, needsMapping: true,
			inUseDeletes: 1 << 20,
			wantWrites: []string{mappings,
				`PUT /rest/api/3/priorityscheme/1 {"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":3}}}`,
				deleteWrite, deleteWrite},
			moreDeletes: true, wantErr: "was still in use 200ms after its issues moved"},
		{name: "in use without a move", inUseDeletes: 1, wantWrites: []string{deleteWrite},
			wantErr: "Priority is still in use."},
		{name: "another scheme holds it", schemes: []string{"1 Default priority scheme", "7 Team"},
			wantErr: "remove it from them first: 7 (Team)"},
		{name: "default priority of the default scheme", schemes: []string{"1 Default priority scheme"}, defaultID: "10100",
			wantErr: "is the default priority of the default priority scheme"},
		{name: "replacement outside the default scheme", schemes: []string{"1 Default priority scheme"}, replaceWith: "9",
			wantErr: "set replace_with_id to one of its priorities"},
		{name: "replacement is itself", schemes: []string{"1 Default priority scheme"}, replaceWith: "10100",
			wantErr: "replace_with_id is priority 10100 itself"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakePriorityJira{
				t: t, exists: !tc.missing, schemes: tc.schemes, defaultPriority: "3",
				defaultPriorities: []string{"1", "2", "3", "10100"}, needsMapping: tc.needsMapping,
				inUseDeletes: tc.inUseDeletes,
			}
			if tc.defaultID != "" {
				fake.defaultPriority = tc.defaultID
			}
			server := httptest.NewServer(http.HandlerFunc(fake.serve))
			defer server.Close()

			err := deletePriority(context.Background(), newTestClient(t, server), "10100", tc.replaceWith)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("deletePriority: %s", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("deletePriority error = %v, want one containing %q", err, tc.wantErr)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			writes := fake.writes
			for tc.moreDeletes && len(writes) > len(tc.wantWrites) && writes[len(writes)-1] == deleteWrite {
				writes = writes[:len(writes)-1]
			}
			if !slices.Equal(writes, tc.wantWrites) {
				t.Errorf("writes:\n  %s\nwant:\n  %s", strings.Join(fake.writes, "\n  "), strings.Join(tc.wantWrites, "\n  "))
			}
		})
	}
}
