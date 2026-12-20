package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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

// FakeJiraUsers serves Jira's user search and group membership endpoints
// from memory:
//
//   - GET /rest/api/3/user/search matches the query against the start of display
//     names, of each word of them, and of email addresses, ignoring case. An
//     email address that Jira hides matches only the whole address. Results are
//     a bare array, limited to 1000 users.
//   - GET /rest/api/3/group/member pages a group's members, leaving out
//     deactivated users unless includeInactiveUsers=true.
//   - POST /rest/api/3/group/user adds a member and answers 400 for a user who
//     is already one.
//   - DELETE /rest/api/3/group/user removes a member and answers 400 for a user
//     who is not one.
//   - A group can be hidden for its first requests, as Jira's eventually
//     consistent groups are just after they are created.
//
// Every endpoint checks its parameters as Jira's specification describes them:
// the group by exactly one of groupId and groupname, the user by accountId.
// It is exported so the acceptance tests in package jira_test can use it too.
type FakeJiraUsers struct {
	t      testing.TB
	server *httptest.Server

	mu      sync.Mutex
	users   []FakeUser
	groups  map[string][]string
	refused map[string]bool
	hidden  map[string]int
	writes  []string
	// searchPage caps the users of a search page, whatever maxResults asks for.
	searchPage int
	searches   int
}

// NewFakeJiraUsers starts a fake site with the given users and no groups.
// Until the test ends, a write waits only a millisecond for a group that Jira
// does not find yet.
func NewFakeJiraUsers(t testing.TB, users ...FakeUser) *FakeJiraUsers {
	t.Helper()
	f := &FakeJiraUsers{
		t:       t,
		users:   users,
		groups:  map[string][]string{},
		refused: map[string]bool{},
		hidden:  map[string]int{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)

	waits := groupVisibleWaits
	groupVisibleWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { groupVisibleWaits = waits })
	return f
}

// URL is the fake site's base URL.
func (f *FakeJiraUsers) URL() string { return f.server.URL }

// AddGroup creates a group with the given members.
func (f *FakeJiraUsers) AddGroup(groupID string, accountIDs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups[groupID] = slices.Clone(accountIDs)
}

// DeleteGroup deletes a group, as someone outside Terraform would.
func (f *FakeJiraUsers) DeleteGroup(groupID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.groups, groupID)
}

// AddMember adds a member, as someone outside Terraform would.
func (f *FakeJiraUsers) AddMember(groupID, accountID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups[groupID] = append(f.groups[groupID], accountID)
}

// RemoveMember removes a member, as someone outside Terraform would.
func (f *FakeJiraUsers) RemoveMember(groupID, accountID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups[groupID] = slices.DeleteFunc(f.groups[groupID], func(id string) bool { return id == accountID })
}

// Members returns a group's members, sorted, and whether the group exists.
func (f *FakeJiraUsers) Members(groupID string) ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	members, ok := f.groups[groupID]
	members = slices.Clone(members)
	slices.Sort(members)
	return members, ok
}

// RefuseWrites makes Jira refuse every membership change of a group with 403,
// as it can for a group that an identity provider syncs.
func (f *FakeJiraUsers) RefuseWrites(groupID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[groupID] = true
}

// HideGroup makes the next n requests that name the group answer 404.
func (f *FakeJiraUsers) HideGroup(groupID string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hidden[groupID] = n
}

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

// Writes returns the membership changes sent, as "POST group account" and
// "DELETE group account", including refused ones.
func (f *FakeJiraUsers) Writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes)
}

func (f *FakeJiraUsers) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/user/search":
		f.search(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/group/member":
		f.listMembers(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/group/user":
		f.addMember(w, r)
	case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/group/user":
		f.removeMember(w, r)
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

func (f *FakeJiraUsers) listMembers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	groupID, ok := f.group(w, r)
	if !ok {
		return
	}
	startAt, maxResults, ok := f.paging(w, q.Get("startAt"), q.Get("maxResults"), 50)
	if !ok {
		return
	}
	inactive := q.Get("includeInactiveUsers") == "true"

	var members []map[string]any
	for _, id := range f.groups[groupID] {
		u, known := f.user(id)
		if !known || (u.Inactive && !inactive) {
			continue
		}
		members = append(members, fakeUserJSON(u, false))
	}
	values := make([]map[string]any, 0)
	for i := startAt; i < len(members) && i < startAt+maxResults; i++ {
		values = append(values, members[i])
	}
	fakeMemberJSON(w, http.StatusOK, map[string]any{
		"startAt":    startAt,
		"maxResults": maxResults,
		"total":      len(members),
		"isLast":     startAt+len(values) >= len(members),
		"values":     values,
	})
}

func (f *FakeJiraUsers) addMember(w http.ResponseWriter, r *http.Request) {
	groupID, ok := f.group(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("fake Jira: add member body: %s", err)
		fakeMemberError(w, http.StatusBadRequest, "invalid body")
		return
	}
	accountID, _ := body["accountId"].(string)
	if accountID == "" || len(body) != 1 {
		f.t.Errorf("fake Jira: add member body must be {accountId}, got %v", body)
		fakeMemberError(w, http.StatusBadRequest, "accountId is required")
		return
	}
	f.writes = append(f.writes, "POST "+groupID+" "+accountID)

	switch {
	case f.refused[groupID]:
		fakeMemberError(w, http.StatusForbidden, "group membership is managed by an identity provider")
	case !f.knownUser(accountID):
		fakeMemberError(w, http.StatusNotFound, "user not found")
	case slices.Contains(f.groups[groupID], accountID):
		fakeMemberError(w, http.StatusBadRequest,
			fmt.Sprintf("Cannot add user. %s is already a member of '%s'", accountID, groupID))
	default:
		f.groups[groupID] = append(f.groups[groupID], accountID)
		fakeMemberJSON(w, http.StatusCreated, map[string]any{"groupId": groupID, "name": groupID})
	}
}

func (f *FakeJiraUsers) removeMember(w http.ResponseWriter, r *http.Request) {
	groupID, ok := f.group(w, r)
	if !ok {
		return
	}
	accountID := r.URL.Query().Get("accountId")
	if accountID == "" {
		f.t.Errorf("fake Jira: remove member needs accountId, got %s", r.URL.RawQuery)
		fakeMemberError(w, http.StatusBadRequest, "accountId is required")
		return
	}
	f.writes = append(f.writes, "DELETE "+groupID+" "+accountID)

	switch {
	case f.refused[groupID]:
		fakeMemberError(w, http.StatusForbidden, "group membership is managed by an identity provider")
	case !f.knownUser(accountID):
		fakeMemberError(w, http.StatusNotFound, "user not found")
	case !slices.Contains(f.groups[groupID], accountID):
		fakeMemberError(w, http.StatusBadRequest,
			fmt.Sprintf("Cannot remove user. %s is not a member of '%s'", accountID, groupID))
	default:
		f.groups[groupID] = slices.DeleteFunc(f.groups[groupID], func(id string) bool { return id == accountID })
		w.WriteHeader(http.StatusOK)
	}
}

// group returns the group a request names, answering 400 unless it names one by
// groupId alone, and 404 when the group does not exist.
func (f *FakeJiraUsers) group(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	groupID := q.Get("groupId")
	if groupID == "" || q.Has("groupname") {
		f.t.Errorf("fake Jira: the group must be named by groupId alone, got %s", r.URL.RawQuery)
		fakeMemberError(w, http.StatusBadRequest, "groupId is required")
		return "", false
	}
	_, ok := f.groups[groupID]
	if f.hidden[groupID] > 0 {
		f.hidden[groupID]--
		ok = false
	}
	if !ok {
		fakeMemberError(w, http.StatusNotFound, "group not found")
		return "", false
	}
	return groupID, true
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

func (f *FakeJiraUsers) user(accountID string) (FakeUser, bool) {
	for _, u := range f.users {
		if u.AccountID == accountID {
			return u, true
		}
	}
	return FakeUser{}, false
}

func (f *FakeJiraUsers) knownUser(accountID string) bool {
	_, ok := f.user(accountID)
	return ok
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
