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
)

// FakeAutomationCloudID is the cloud ID of the fake site.
const FakeAutomationCloudID = "0b1c2d3e-4f50-4617-8293-a4b5c6d7e8f9"

// fakeAutomationBase is where the fake serves the automation rule API.
const fakeAutomationBase = "/automation/public/jira/" + FakeAutomationCloudID + "/rest/v1"

// FakeAutomation serves a site's GET /_edge/tenant_info and the gateway's
// automation rule API from memory, with the behaviour found on a real site:
//
//   - A create or update needs name, actor, authorAccountId,
//     canOtherRuleTrigger (null allowed), notifyOnError, writeAccessType,
//     state, ruleScopeARIs, a trigger and at least one component, and a
//     schemaVersion key (null allowed) on the trigger and each component.
//     Without one of them, Jira says only that the body could not be parsed.
//   - A rule gets a UUID, created and updated times, and a UUID on its trigger
//     and each component. Components get the keys Jira fills in: children,
//     conditions, conditionParentId, connectionId and parentId. schemaVersion
//     becomes the component's current version, whatever was sent. A comment
//     action and a manual trigger get their default values. A rule without
//     labels, collaborators or description gets them empty.
//   - An update replaces the rule's content, state and scope. A component
//     without an ID gets a new ID.
//   - A scope is the site, one project type, or projects.
//   - Only a disabled rule can be deleted. A DELETE without
//     Content-Type: application/json gets 415.
//   - A rule that does not exist gets 404.
//   - GET /rule/summary pages with an opaque cursor in links.next, a query
//     string such as "?cursor=...&limit=100".
//
// It is exported so the acceptance tests in package jira_test can use it too.
type FakeAutomation struct {
	t      testing.TB
	server *httptest.Server

	mu     sync.Mutex
	rules  map[string]map[string]any
	order  []string
	nextID int
	calls  []string
}

// NewFakeAutomation starts the fake and stops it when the test ends.
func NewFakeAutomation(t testing.TB) *FakeAutomation {
	t.Helper()
	f := &FakeAutomation{t: t, rules: map[string]map[string]any{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// URL returns the fake's URL. It is both the site and the API gateway.
func (f *FakeAutomation) URL() string { return f.server.URL }

// Calls returns the writes the fake served, such as "PUT /rule/{uuid}/state".
func (f *FakeAutomation) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// ResetCalls forgets the writes served so far.
func (f *FakeAutomation) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// UUIDs returns the UUIDs of the rules, oldest first.
func (f *FakeAutomation) UUIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.order)
}

// Rule returns a copy of a stored rule, or nil.
func (f *FakeAutomation) Rule(uuid string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	rule, ok := f.rules[uuid]
	if !ok {
		return nil
	}
	return deepCopyJSON(rule).(map[string]any)
}

// Edit changes a stored rule, as a change in Jira's UI would.
func (f *FakeAutomation) Edit(uuid string, edit func(rule map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rule, ok := f.rules[uuid]
	if !ok {
		f.t.Fatalf("fake has no rule %s", uuid)
	}
	edit(rule)
}

// Remove deletes a stored rule, as a delete in Jira's UI would.
func (f *FakeAutomation) Remove(uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeLocked(uuid)
}

// Add stores a rule as is, with a new UUID, and returns the UUID.
func (f *FakeAutomation) Add(rule map[string]any) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	uuid := f.newUUIDLocked()
	rule = deepCopyJSON(rule).(map[string]any)
	rule["uuid"] = uuid
	f.rules[uuid] = rule
	f.order = append(f.order, uuid)
	return uuid
}

func (f *FakeAutomation) removeLocked(uuid string) {
	delete(f.rules, uuid)
	f.order = slices.DeleteFunc(f.order, func(id string) bool { return id == uuid })
}

func (f *FakeAutomation) newUUIDLocked() string {
	f.nextID++
	return fmt.Sprintf("019b3a5c-0000-7000-8000-%012d", f.nextID)
}

func (f *FakeAutomation) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Method == http.MethodGet && r.URL.Path == "/_edge/tenant_info" {
		writeFakeJSON(w, http.StatusOK, map[string]string{"cloudId": FakeAutomationCloudID})
		return
	}

	if user, token, ok := r.BasicAuth(); !ok || user == "" || token == "" {
		writeFakeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
		return
	}

	path, ok := strings.CutPrefix(r.URL.Path, fakeAutomationBase)
	if !ok {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, r.Method+" "+path)
	}

	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && path == "/rule/summary":
		f.serveSummary(w, r)
	case r.Method == http.MethodPost && path == "/rule":
		f.serveCreate(w, r)
	case len(parts) == 2 && parts[0] == "rule":
		f.serveRule(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "rule" && parts[2] == "state" && r.Method == http.MethodPut:
		f.serveState(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "rule" && parts[2] == "rule-scope" && r.Method == http.MethodPut:
		f.serveScope(w, r, parts[1])
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusForbidden)
	}
}

func (f *FakeAutomation) serveSummary(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 100 {
			writeFakeError(w, http.StatusBadRequest, "'limit' must be in the range [1,100]")
			return
		}
		limit = n
	}
	start := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(c, "after-"))
		if err != nil {
			writeFakeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		start = n
	}

	data := []map[string]any{}
	end := min(start+limit, len(f.order))
	for _, uuid := range f.order[start:end] {
		rule := f.rules[uuid]
		data = append(data, map[string]any{
			"uuid":          uuid,
			"name":          rule["name"],
			"state":         rule["state"],
			"ruleScopeARIs": rule["ruleScopeARIs"],
		})
	}
	links := map[string]any{"self": "?limit=" + strconv.Itoa(limit), "next": nil, "prev": nil}
	if end < len(f.order) {
		links["next"] = fmt.Sprintf("?cursor=after-%d&limit=%d", end, limit)
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"links": links, "data": data})
}

func (f *FakeAutomation) serveCreate(w http.ResponseWriter, r *http.Request) {
	rule, ok := f.decodeRule(w, r)
	if !ok {
		return
	}
	if _, has := rule["uuid"]; has {
		writeFakeError(w, http.StatusBadRequest, "the fake does not take a rule UUID")
		return
	}

	uuid := f.newUUIDLocked()
	stored := f.storeLocked(rule, nil)
	stored["uuid"] = uuid
	stored["created"] = 1766150000.123
	stored["updated"] = 1766150000.123
	f.rules[uuid] = stored
	f.order = append(f.order, uuid)
	writeFakeJSON(w, http.StatusCreated, map[string]string{"ruleUuid": uuid})
}

func (f *FakeAutomation) serveRule(w http.ResponseWriter, r *http.Request, uuid string) {
	existing, ok := f.rules[uuid]
	if !ok {
		writeFakeError(w, http.StatusNotFound, "rule not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeFakeJSON(w, http.StatusOK, map[string]any{"rule": existing, "connections": []any{}})

	case http.MethodPut:
		rule, ok := f.decodeRule(w, r)
		if !ok {
			return
		}
		stored := f.storeLocked(rule, existing)
		stored["uuid"] = uuid
		stored["created"] = existing["created"]
		stored["updated"] = 1766160000.456
		f.rules[uuid] = stored
		writeFakeJSON(w, http.StatusOK, map[string]string{"ruleUuid": uuid})

	case http.MethodDelete:
		if r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		if existing["state"] != "DISABLED" {
			writeFakeJSON(w, http.StatusBadRequest, map[string]any{
				"errorMessages": []string{"Rule cannot be deleted unless it is already disabled."}, "status": 400,
			})
			return
		}
		f.removeLocked(uuid)
		w.WriteHeader(http.StatusOK)

	default:
		w.WriteHeader(http.StatusForbidden)
	}
}

func (f *FakeAutomation) serveState(w http.ResponseWriter, r *http.Request, uuid string) {
	existing, ok := f.rules[uuid]
	if !ok {
		writeFakeError(w, http.StatusNotFound, "rule not found")
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Value != "ENABLED" && body.Value != "DISABLED") {
		writeFakeError(w, http.StatusBadRequest, "value must be ENABLED or DISABLED")
		return
	}
	existing["state"] = body.Value
	w.WriteHeader(http.StatusOK)
}

func (f *FakeAutomation) serveScope(w http.ResponseWriter, r *http.Request, uuid string) {
	existing, ok := f.rules[uuid]
	if !ok {
		writeFakeError(w, http.StatusNotFound, "rule not found")
		return
	}
	var body struct {
		RuleScopeARIs []string `json:"ruleScopeARIs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeFakeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := checkFakeScope(body.RuleScopeARIs); msg != "" {
		writeFakeError(w, http.StatusBadRequest, msg)
		return
	}
	existing["ruleScopeARIs"] = toAnySlice(body.RuleScopeARIs)
	w.WriteHeader(http.StatusOK)
}

// fakeParseError is all a real site says about a rule it cannot parse.
const fakeParseError = "The request body could not be parsed, please ensure the values provided are valid."

// decodeRule reads a create or update body and checks what a real site
// checks.
func (f *FakeAutomation) decodeRule(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body struct {
		Rule map[string]any `json:"rule"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Rule == nil {
		writeFakeError(w, http.StatusBadRequest, fakeParseError)
		return nil, false
	}
	rule := body.Rule
	for _, key := range []string{"name", "actor", "authorAccountId", "notifyOnError", "writeAccessType", "state", "ruleScopeARIs"} {
		if rule[key] == nil {
			writeFakeError(w, http.StatusBadRequest, fakeParseError)
			return nil, false
		}
	}
	if _, ok := rule["canOtherRuleTrigger"]; !ok {
		writeFakeError(w, http.StatusBadRequest, fakeParseError)
		return nil, false
	}
	trigger, ok := rule["trigger"].(map[string]any)
	if !ok || !hasFakeSchemaVersions(trigger) {
		writeFakeError(w, http.StatusBadRequest, fakeParseError)
		return nil, false
	}
	components, _ := rule["components"].([]any)
	for _, c := range components {
		component, ok := c.(map[string]any)
		if !ok || !hasFakeSchemaVersions(component) {
			writeFakeError(w, http.StatusBadRequest, fakeParseError)
			return nil, false
		}
	}
	if len(components) == 0 {
		writeFakeError(w, http.StatusBadRequest, "Automation rule must contain at least one valid condition or action.")
		return nil, false
	}
	if state := rule["state"]; state != "ENABLED" && state != "DISABLED" {
		writeFakeError(w, http.StatusBadRequest, fakeParseError)
		return nil, false
	}
	if msg := checkFakeScope(jsonStrings(rule["ruleScopeARIs"])); msg != "" {
		writeFakeError(w, http.StatusBadRequest, msg)
		return nil, false
	}
	return rule, true
}

// hasFakeSchemaVersions reports whether a component and its children and
// conditions all have a schemaVersion key.
func hasFakeSchemaVersions(component map[string]any) bool {
	if _, ok := component["schemaVersion"]; !ok {
		return false
	}
	for _, key := range []string{"children", "conditions"} {
		items, _ := component[key].([]any)
		for _, item := range items {
			child, ok := item.(map[string]any)
			if !ok || !hasFakeSchemaVersions(child) {
				return false
			}
		}
	}
	return true
}

// storeLocked returns the rule as the fake stores it: with the keys and IDs
// a real site adds.
func (f *FakeAutomation) storeLocked(rule, existing map[string]any) map[string]any {
	stored := deepCopyJSON(rule).(map[string]any)
	for key, value := range map[string]any{
		"collaborators": []any{},
		"labels":        []any{},
		"description":   "",
	} {
		if _, ok := stored[key]; !ok {
			stored[key] = value
		}
	}
	if stored["canOtherRuleTrigger"] == nil {
		stored["canOtherRuleTrigger"] = false
	}

	trigger := stored["trigger"].(map[string]any)
	f.fillComponentLocked(trigger, nil)
	trigger["schemaVersion"] = 3
	delete(trigger, "parentId")
	delete(trigger, "children")
	delete(trigger, "conditionParentId")
	for _, c := range stored["components"].([]any) {
		if component, ok := c.(map[string]any); ok {
			f.fillComponentLocked(component, nil)
		}
	}
	return stored
}

func (f *FakeAutomation) fillComponentLocked(component map[string]any, parentID any) {
	if _, ok := component["id"]; !ok {
		f.nextID++
		component["id"] = fmt.Sprintf("e23a1d46-f3f8-481f-aae7-%012d", f.nextID)
	}
	for key, value := range map[string]any{
		"children":          []any{},
		"conditions":        []any{},
		"conditionParentId": nil,
		"connectionId":      nil,
		"parentId":          parentID,
	} {
		if _, ok := component[key]; !ok {
			component[key] = value
		}
	}
	component["schemaVersion"] = 2
	if value, ok := component["value"].(map[string]any); ok {
		componentType, _ := component["type"].(string)
		for key, def := range fakeValueDefaults[componentType] {
			if _, ok := value[key]; !ok {
				value[key] = def
			}
		}
	}
	for _, key := range []string{"children", "conditions"} {
		if items, ok := component[key].([]any); ok {
			for _, item := range items {
				if child, ok := item.(map[string]any); ok {
					f.fillComponentLocked(child, component["id"])
				}
			}
		}
	}
}

// fakeValueDefaults are the values Jira adds to a component's value, by type.
var fakeValueDefaults = map[string]map[string]any{
	"jira.issue.comment":        {"commentVisibility": nil, "sendNotifications": true, "addCommentOnce": false},
	"jira.manual.trigger.issue": {"inputFromUsers": false, "inputPrompts": []any{}, "groups": []any{}, "issueFilter": nil, "jQLFilter": nil},
}

// checkFakeScope returns why a real site would refuse the scope ARIs, or "".
func checkFakeScope(aris []string) string {
	if len(aris) == 0 {
		return "The set of ARIs provided cannot be empty."
	}
	var sites, projects int
	for _, ari := range aris {
		switch {
		case ari == "ari:cloud:jira::site/"+FakeAutomationCloudID:
			sites++
		case strings.HasPrefix(ari, "ari:cloud:jira:"+FakeAutomationCloudID+":project/"):
			projects++
		case strings.HasPrefix(ari, "ari:cloud:jira-") && strings.HasSuffix(ari, "::site/"+FakeAutomationCloudID):
			sites++
		default:
			return fmt.Sprintf("invalid scope ARI %q", ari)
		}
	}
	if sites > 1 || (sites == 1 && projects > 0) {
		return "The space scope for this rule is invalid"
	}
	return ""
}

func writeFakeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeFakeError(w http.ResponseWriter, status int, title string) {
	writeFakeJSON(w, status, map[string]any{"errors": []map[string]any{{
		"id": "00000000-0000-0000-0000-000000000000", "status": status, "code": "fake.error", "title": title,
	}}})
}

func toAnySlice(strs []string) []any {
	items := make([]any, len(strs))
	for i, s := range strs {
		items[i] = s
	}
	return items
}

// deepCopyJSON copies a decoded JSON value.
func deepCopyJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, item := range t {
			m[k] = deepCopyJSON(item)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, item := range t {
			s[i] = deepCopyJSON(item)
		}
		return s
	default:
		return v
	}
}
