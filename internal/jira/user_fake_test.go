package jira

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// FakeUser is a user of FakeJiraUsers.
type FakeUser struct {
	AccountID   string
	DisplayName string
	Email       string
	// EmailHidden makes Jira leave the email address out of its answers, as a
	// user's profile visibility settings can.
	EmailHidden bool
	Inactive    bool
	AccountType string
}

// FakeJiraUsers serves Jira's user search from memory:
//
//   - GET /rest/api/3/user/search matches the query against the start of display
//     names, of each word of them, and of email addresses, ignoring case. An
//     email address that Jira hides matches only the whole address. Results are
//     a bare array, limited to 1000 users.
//
// It checks its parameters as Jira's specification describes them.
// It is exported so the acceptance tests in package jira_test can use it too.
type FakeJiraUsers struct {
	t      testing.TB
	server *httptest.Server

	mu    sync.Mutex
	users []FakeUser
	// searchPage caps the users of a search page, whatever maxResults asks for.
	searchPage int
	searches   int
}

// NewFakeJiraUsers starts a fake site with the given users.
func NewFakeJiraUsers(t testing.TB, users ...FakeUser) *FakeJiraUsers {
	t.Helper()
	f := &FakeJiraUsers{t: t, users: users}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// URL is the fake site's base URL.
func (f *FakeJiraUsers) URL() string { return f.server.URL }

// LimitSearchPages makes every user search page hold at most n users.
func (f *FakeJiraUsers) LimitSearchPages(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchPage = n
}

// Searches returns how many user search requests the fake served.
func (f *FakeJiraUsers) Searches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.searches
}

func (f *FakeJiraUsers) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/user/search":
		f.search(w, r)
	default:
		f.t.Errorf("fake Jira: unexpected request %s %s", r.Method, r.URL)
		fakeMemberError(w, http.StatusNotFound, "unexpected request")
	}
}

func (f *FakeJiraUsers) search(w http.ResponseWriter, r *http.Request) {
	f.searches++
	q := r.URL.Query()
	query := q.Get("query")
	if query == "" || q.Has("accountId") || q.Has("property") {
		f.t.Errorf("fake Jira: user search needs query alone, got %s", r.URL.RawQuery)
		fakeMemberError(w, http.StatusBadRequest, "query is required")
		return
	}
	startAt, maxResults, ok := f.paging(w, q.Get("startAt"), q.Get("maxResults"), 1000)
	if !ok {
		return
	}

	var found []FakeUser
	for _, u := range f.users {
		if !u.Inactive && fakeUserMatches(u, query) && len(found) < 1000 {
			found = append(found, u)
		}
	}
	if f.searchPage > 0 {
		maxResults = min(maxResults, f.searchPage)
	}
	page := make([]map[string]any, 0)
	for i := startAt; i < len(found) && i < startAt+maxResults; i++ {
		page = append(page, fakeUserJSON(found[i], true))
	}
	fakeMemberJSON(w, http.StatusOK, page)
}

// fakeUserMatches reports whether Jira's user search finds the user for the query.
func fakeUserMatches(u FakeUser, query string) bool {
	query = strings.ToLower(query)
	if u.EmailHidden {
		if strings.EqualFold(u.Email, query) {
			return true
		}
	} else if strings.HasPrefix(strings.ToLower(u.Email), query) {
		return true
	}
	name := strings.ToLower(u.DisplayName)
	if strings.HasPrefix(name, query) {
		return true
	}
	for _, word := range strings.Fields(name) {
		if strings.HasPrefix(word, query) {
			return true
		}
	}
	return false
}

// paging reads startAt and maxResults, answering 400 when maxResults is outside 1..limit.
func (f *FakeJiraUsers) paging(w http.ResponseWriter, startAtParam, maxResultsParam string, limit int) (int, int, bool) {
	startAt, maxResults := 0, 50
	var err error
	if startAtParam != "" {
		if startAt, err = strconv.Atoi(startAtParam); err != nil || startAt < 0 {
			f.t.Errorf("fake Jira: bad startAt %q", startAtParam)
			fakeMemberError(w, http.StatusBadRequest, "bad startAt")
			return 0, 0, false
		}
	}
	if maxResultsParam != "" {
		if maxResults, err = strconv.Atoi(maxResultsParam); err != nil || maxResults < 1 || maxResults > limit {
			f.t.Errorf("fake Jira: maxResults %q is outside 1..%d", maxResultsParam, limit)
			fakeMemberError(w, http.StatusBadRequest, "bad maxResults")
			return 0, 0, false
		}
	}
	return startAt, maxResults, true
}

func fakeUserJSON(u FakeUser, withEmail bool) map[string]any {
	accountType := u.AccountType
	if accountType == "" {
		accountType = "atlassian"
	}
	m := map[string]any{
		"accountId":   u.AccountID,
		"accountType": accountType,
		"displayName": u.DisplayName,
		"active":      !u.Inactive,
	}
	if withEmail && !u.EmailHidden && u.Email != "" {
		m["emailAddress"] = u.Email
	}
	return m
}

func fakeMemberJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fakeMemberError(w http.ResponseWriter, status int, message string) {
	fakeMemberJSON(w, status, map[string]any{"errorMessages": []string{message}, "errors": map[string]any{}})
}
