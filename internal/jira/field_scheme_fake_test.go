package jira

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// FakeFieldSchemes serves Jira's field scheme endpoints from memory, with the
// behaviour found on a real site:
//
//   - A new scheme starts with every field of the catalog marked Seed.
//   - A field without the REMOVE operation cannot be removed or limited to some
//     work types, and a setting without its CHANGE_ operation cannot be sent, even
//     unchanged.
//   - Limiting a field drops its default settings and gives each work type a full
//     entry. Making it available everywhere again resets the defaults and keeps
//     only the entries that differ from them.
//   - An override equal to the default is not stored. Default settings sent for a
//     limited field, and overrides for a work type it is not on, are ignored.
//   - Requests are limited to 100 fields, and parameter removals to 100.
//
// It is exported so the acceptance tests in package jira_test can use it too.
type FakeFieldSchemes struct {
	t      testing.TB
	server *httptest.Server

	mu        sync.Mutex
	catalog   map[string]FakeFieldDef
	workTypes []string
	schemes   map[string]*fakeFieldScheme
	projects  map[string]string
	nextID    int
	writes    []string

	// failReadsAfterParams makes field reads fail once a settings write is served.
	failReadsAfterParams bool
	failFieldReads       bool
}

// FakeFieldDef is a field of the fake site.
type FakeFieldDef struct {
	ID string
	// Ops are Jira's allowedOperations for the field.
	Ops []string
	// Seed puts the field into every new scheme, with Defaults or, when SeedOn is
	// set, limited to those work types with Defaults on each.
	Seed    bool
	SeedOn  []string
	Default FakeFieldParams
}

// FakeFieldParams are a field's settings. Nil attributes are absent.
type FakeFieldParams struct {
	Required    *bool
	Description *string
	Renderer    *string
}

type fakeFieldScheme struct {
	ID          string
	Name        string
	Description string
	Default     bool
	Fields      map[string]*fakeSchemeField
}

type fakeSchemeField struct {
	RestrictedTo []string
	Params       FakeFieldParams
	WorkTypes    map[string]FakeFieldParams
}

// Ops sets for catalog fields.
var (
	FakeOpsLocked       = []string{"ADD"}
	FakeOpsLockedDesc   = []string{"ADD", "CHANGE_DESCRIPTION"}
	FakeOpsRemovable    = []string{"ADD", "REMOVE", "CHANGE_REQUIRED", "CHANGE_DESCRIPTION"}
	FakeOpsRemovableTxt = []string{"ADD", "REMOVE", "CHANGE_REQUIRED", "CHANGE_DESCRIPTION", "CHANGE_RENDERER_TYPE"}
)

func fakeBool(b bool) *bool       { return &b }
func fakeString(s string) *string { return &s }

// FakeTextRenderer and FakeWikiRenderer are Jira's renderer types.
const (
	FakeTextRenderer = "jira-text-renderer"
	FakeWikiRenderer = "atlassian-wiki-renderer"
)

// DefaultFakeFieldCatalog is a small site: locked system and app fields, one
// hidden field, removable system fields, and custom fields that new schemes lack.
func DefaultFakeFieldCatalog() []FakeFieldDef {
	text := fakeString(FakeTextRenderer)
	wiki := fakeString(FakeWikiRenderer)
	return []FakeFieldDef{
		{ID: "summary", Ops: FakeOpsLockedDesc, Seed: true, Default: FakeFieldParams{Required: fakeBool(true), Renderer: text}},
		{ID: "issuetype", Ops: FakeOpsLockedDesc, Seed: true, Default: FakeFieldParams{Required: fakeBool(true), Renderer: text}},
		{ID: "customfield_10000", Ops: FakeOpsLocked, Seed: true, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
		{ID: "customfield_10011", Ops: FakeOpsLocked, Seed: true, SeedOn: []string{"10000"},
			Default: FakeFieldParams{Required: fakeBool(false), Description: fakeString("Provide a short name to identify this epic."), Renderer: text}},
		{ID: "dataclassification", Seed: true, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
		{ID: "reporter", Ops: FakeOpsRemovable, Seed: true, Default: FakeFieldParams{Required: fakeBool(true), Renderer: text}},
		{ID: "labels", Ops: FakeOpsRemovable, Seed: true, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
		{ID: "description", Ops: FakeOpsRemovable, Seed: true, Default: FakeFieldParams{Required: fakeBool(false), Renderer: wiki}},
		{ID: "environment", Ops: FakeOpsRemovable, Seed: true,
			Default: FakeFieldParams{Required: fakeBool(false), Description: fakeString("For example operating system."), Renderer: wiki}},
		{ID: "duedate", Ops: FakeOpsRemovable, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
		{ID: "customfield_10100", Ops: FakeOpsRemovableTxt, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
		{ID: "customfield_10101", Ops: FakeOpsRemovable, Default: FakeFieldParams{Required: fakeBool(false), Renderer: text}},
	}
}

// FakeWorkTypes are the work types of the fake site: Epic, Story, Task and Bug.
var FakeWorkTypes = []string{"10000", "10001", "10002", "10003"}

// NewFakeFieldSchemes starts the fake with Jira's default scheme (ID 1) and stops
// it when the test ends.
func NewFakeFieldSchemes(t testing.TB, catalog []FakeFieldDef) *FakeFieldSchemes {
	t.Helper()
	f := &FakeFieldSchemes{
		t:         t,
		catalog:   map[string]FakeFieldDef{},
		workTypes: FakeWorkTypes,
		schemes:   map[string]*fakeFieldScheme{},
		projects:  map[string]string{},
		nextID:    100,
	}
	for _, def := range catalog {
		f.catalog[def.ID] = def
	}
	def := f.newSchemeLocked("Default Field Scheme", "The default field scheme")
	delete(f.schemes, def.ID)
	def.ID, def.Default = "1", true
	f.schemes["1"] = def
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// URL is the base URL to point the provider at.
func (f *FakeFieldSchemes) URL() string { return f.server.URL }

// AddProject adds a project that uses the default scheme.
func (f *FakeFieldSchemes) AddProject(projectID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects[projectID] = "1"
}

// DeleteProject removes a project, as if someone deleted it in Jira.
func (f *FakeFieldSchemes) DeleteProject(projectID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.projects, projectID)
}

// ProjectScheme returns the scheme a project uses.
func (f *FakeFieldSchemes) ProjectScheme(projectID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.projects[projectID]
}

// SetProjectScheme assigns a project a scheme directly.
func (f *FakeFieldSchemes) SetProjectScheme(projectID, schemeID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects[projectID] = schemeID
}

// CreateScheme creates a scheme directly, as if someone made it in Jira, and
// returns its ID.
func (f *FakeFieldSchemes) CreateScheme(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newSchemeLocked(name, "").ID
}

// DeleteScheme deletes a scheme directly, as if someone deleted it in Jira.
func (f *FakeFieldSchemes) DeleteScheme(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.schemes, id)
}

// SchemeIDs returns the IDs of the schemes, sorted.
func (f *FakeFieldSchemes) SchemeIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.schemes))
	for id := range f.schemes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// SchemeName returns a scheme's name and whether it exists.
func (f *FakeFieldSchemes) SchemeName(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.schemes[id]; s != nil {
		return s.Name, true
	}
	return "", false
}

// FieldIDs returns the IDs of a scheme's fields, sorted.
func (f *FakeFieldSchemes) FieldIDs(schemeID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.schemes[schemeID]
	if s == nil {
		return nil
	}
	ids := make([]string, 0, len(s.Fields))
	for id := range s.Fields {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// FieldJSON returns a scheme field as the search endpoint returns it, without its
// allowed operations, or "" when the scheme lacks it.
func (f *FakeFieldSchemes) FieldJSON(schemeID, fieldID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.schemes[schemeID]
	if s == nil || s.Fields[fieldID] == nil {
		return ""
	}
	v := f.fieldJSONLocked(fieldID, s.Fields[fieldID])
	delete(v, "allowedOperations")
	data, _ := json.Marshal(v)
	return string(data)
}

// EditField changes a scheme field directly, as if someone edited it in Jira.
func (f *FakeFieldSchemes) EditField(schemeID, fieldID string, edit func(restrictedTo *[]string, params *FakeFieldParams, workTypes map[string]FakeFieldParams)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sf := f.schemes[schemeID].Fields[fieldID]
	if sf == nil {
		sf = &fakeSchemeField{Params: f.catalog[fieldID].Default, WorkTypes: map[string]FakeFieldParams{}}
		f.schemes[schemeID].Fields[fieldID] = sf
	}
	edit(&sf.RestrictedTo, &sf.Params, sf.WorkTypes)
}

// RemoveField removes a field from a scheme directly.
func (f *FakeFieldSchemes) RemoveField(schemeID, fieldID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.schemes[schemeID].Fields, fieldID)
}

// Writes returns the write requests served, as "METHOD path".
func (f *FakeFieldSchemes) Writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes)
}

// FailFieldReadsAfterParameterWrite makes every read of a scheme's fields fail
// with 400 once a request that changes field settings has been served, as if
// Jira failed right after the apply wrote.
func (f *FakeFieldSchemes) FailFieldReadsAfterParameterWrite() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failReadsAfterParams = true
}

// ResetWrites forgets the writes served so far.
func (f *FakeFieldSchemes) ResetWrites() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = nil
}

func (f *FakeFieldSchemes) newSchemeLocked(name, description string) *fakeFieldScheme {
	f.nextID++
	s := &fakeFieldScheme{ID: strconv.Itoa(f.nextID), Name: name, Description: description, Fields: map[string]*fakeSchemeField{}}
	for id, def := range f.catalog {
		if !def.Seed {
			continue
		}
		sf := &fakeSchemeField{Params: def.Default, WorkTypes: map[string]FakeFieldParams{}}
		if len(def.SeedOn) > 0 {
			sf.RestrictedTo = slices.Clone(def.SeedOn)
			sf.Params = FakeFieldParams{}
			for _, t := range def.SeedOn {
				sf.WorkTypes[t] = def.Default
			}
		}
		s.Fields[id] = sf
	}
	f.schemes[s.ID] = s
	return s
}

func (f *FakeFieldSchemes) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	body, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	}

	p := strings.TrimPrefix(r.URL.Path, "/rest/api/3/config/fieldschemes")
	if p == r.URL.Path {
		fakeSchemeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"not found"}})
		return
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")

	switch {
	case p == "" && r.Method == http.MethodGet:
		f.listSchemes(w, r)
	case p == "" && r.Method == http.MethodPost:
		f.createScheme(w, body)
	case p == "/fields" && r.Method == http.MethodPut:
		f.associateFields(w, body)
	case p == "/fields" && r.Method == http.MethodDelete:
		f.removeFields(w, body)
	case p == "/fields/parameters" && r.Method == http.MethodPut:
		f.updateParameters(w, body)
		f.failFieldReads = f.failReadsAfterParams
	case p == "/fields/parameters" && r.Method == http.MethodDelete:
		f.removeParameters(w, body)
	case p == "/projects" && r.Method == http.MethodGet:
		f.listProjects(w, r)
	case p == "/projects" && r.Method == http.MethodPut:
		f.assignProjects(w, body)
	case len(parts) == 1 && r.Method == http.MethodGet:
		f.getScheme(w, parts[0])
	case len(parts) == 1 && r.Method == http.MethodPut:
		f.updateScheme(w, parts[0], body)
	case len(parts) == 1 && r.Method == http.MethodDelete:
		f.deleteScheme(w, parts[0])
	case len(parts) == 2 && parts[1] == "fields" && r.Method == http.MethodGet && f.failFieldReads:
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"Field read failed"}})
	case len(parts) == 2 && parts[1] == "fields" && r.Method == http.MethodGet:
		f.listFields(w, r, parts[0])
	default:
		fakeSchemeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"no route " + r.Method + " " + p}})
	}
}

func fakeSchemeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fakeSchemeNotFound(w http.ResponseWriter) {
	fakeSchemeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"The field scheme was not found."}})
}

// fakeSchemePage writes one page of values, honouring startAt and maxResults (at
// most 100, as Jira allows).
func fakeSchemePage(w http.ResponseWriter, r *http.Request, values []any) {
	startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	maxResults := 50
	if m := r.URL.Query().Get("maxResults"); m != "" {
		maxResults, _ = strconv.Atoi(m)
	}
	if maxResults > 100 || maxResults < 1 || startAt < 0 {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad page"}})
		return
	}
	end := min(startAt+maxResults, len(values))
	page := []any{}
	if startAt < len(values) {
		page = values[startAt:end]
	}
	fakeSchemeJSON(w, http.StatusOK, map[string]any{
		"startAt": startAt, "maxResults": maxResults, "total": len(values), "isLast": end >= len(values), "values": page,
	})
}

func (f *FakeFieldSchemes) schemeJSONLocked(s *fakeFieldScheme, numericID bool) map[string]any {
	var id any = s.ID
	if numericID {
		id, _ = strconv.Atoi(s.ID)
	}
	v := map[string]any{"id": id, "name": s.Name, "isDefault": s.Default, "fieldsCount": len(s.Fields)}
	if s.Description != "" {
		v["description"] = s.Description
	}
	return v
}

func (f *FakeFieldSchemes) sortedSchemesLocked() []*fakeFieldScheme {
	schemes := make([]*fakeFieldScheme, 0, len(f.schemes))
	for _, s := range f.schemes {
		schemes = append(schemes, s)
	}
	slices.SortFunc(schemes, func(a, b *fakeFieldScheme) int { return strings.Compare(a.Name, b.Name) })
	return schemes
}

func (f *FakeFieldSchemes) listSchemes(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(r.URL.Query().Get("query"))
	values := []any{}
	for _, s := range f.sortedSchemesLocked() {
		if query != "" && !strings.Contains(strings.ToLower(s.Name), query) && !strings.Contains(strings.ToLower(s.Description), query) {
			continue
		}
		values = append(values, f.schemeJSONLocked(s, true))
	}
	fakeSchemePage(w, r, values)
}

func (f *FakeFieldSchemes) nameTakenLocked(name, except string) bool {
	for _, s := range f.schemes {
		if s.Name == name && s.ID != except {
			return true
		}
	}
	return false
}

func (f *FakeFieldSchemes) createScheme(w http.ResponseWriter, body []byte) {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if json.Unmarshal(body, &req) != nil || req.Name == "" {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"name is required"}})
		return
	}
	if f.nameTakenLocked(req.Name, "") {
		fakeSchemeJSON(w, http.StatusConflict, map[string]any{"errorMessages": []string{"Field association scheme with provided name already exists."}})
		return
	}
	s := f.newSchemeLocked(req.Name, req.Description)
	id, _ := strconv.Atoi(s.ID)
	fakeSchemeJSON(w, http.StatusOK, map[string]any{"id": id, "name": s.Name, "description": s.Description})
}

func (f *FakeFieldSchemes) getScheme(w http.ResponseWriter, id string) {
	s := f.schemes[id]
	if s == nil {
		fakeSchemeNotFound(w)
		return
	}
	fakeSchemeJSON(w, http.StatusOK, f.schemeJSONLocked(s, false))
}

func (f *FakeFieldSchemes) updateScheme(w http.ResponseWriter, id string, body []byte) {
	s := f.schemes[id]
	if s == nil {
		fakeSchemeNotFound(w)
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	if req.Name != nil {
		if f.nameTakenLocked(*req.Name, id) {
			fakeSchemeJSON(w, http.StatusConflict, map[string]any{"errorMessages": []string{"Field association scheme with provided name already exists."}})
			return
		}
		s.Name = *req.Name
	}
	if req.Description != nil {
		s.Description = *req.Description
	}
	n, _ := strconv.Atoi(id)
	fakeSchemeJSON(w, http.StatusOK, map[string]any{"id": n, "name": s.Name, "description": s.Description})
}

func (f *FakeFieldSchemes) deleteScheme(w http.ResponseWriter, id string) {
	s := f.schemes[id]
	if s == nil {
		fakeSchemeNotFound(w)
		return
	}
	if s.Default {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The default scheme cannot be deleted"}})
		return
	}
	for _, schemeID := range f.projects {
		if schemeID == id {
			fakeSchemeJSON(w, http.StatusConflict, map[string]any{"errorMessages": []string{"Scheme is in use and cannot be deleted"}})
			return
		}
	}
	delete(f.schemes, id)
	fakeSchemeJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": true})
}

func fakeParamsJSON(p FakeFieldParams) map[string]any {
	v := map[string]any{}
	if p.Required != nil {
		v["isRequired"] = *p.Required
	}
	if p.Description != nil {
		v["description"] = *p.Description
	}
	if p.Renderer != nil {
		v["rendererType"] = *p.Renderer
	}
	return v
}

func (f *FakeFieldSchemes) fieldJSONLocked(id string, sf *fakeSchemeField) map[string]any {
	v := map[string]any{"fieldId": id}
	if ops := f.catalog[id].Ops; len(ops) > 0 {
		v["allowedOperations"] = ops
	}
	if len(sf.RestrictedTo) == 0 {
		v["parameters"] = fakeParamsJSON(sf.Params)
	} else {
		v["restrictedToWorkTypes"] = sf.RestrictedTo
	}
	var entries []any
	for _, t := range f.workTypes {
		if p, ok := sf.WorkTypes[t]; ok {
			e := fakeParamsJSON(p)
			e["workTypeId"] = t
			entries = append(entries, e)
		}
	}
	if len(entries) > 0 {
		v["workTypeParameters"] = entries
	}
	return v
}

func (f *FakeFieldSchemes) listFields(w http.ResponseWriter, r *http.Request, id string) {
	s := f.schemes[id]
	if s == nil {
		fakeSchemeNotFound(w)
		return
	}
	ids := make([]string, 0, len(s.Fields))
	for fid := range s.Fields {
		ids = append(ids, fid)
	}
	slices.Sort(ids)
	values := []any{}
	for _, fid := range ids {
		values = append(values, f.fieldJSONLocked(fid, s.Fields[fid]))
	}
	fakeSchemePage(w, r, values)
}

func (f *FakeFieldSchemes) hasOp(fieldID, op string) bool {
	return slices.Contains(f.catalog[fieldID].Ops, op)
}

type fakeBulkResult = map[string]any

func fakeBulkReply(w http.ResponseWriter, results []fakeBulkResult) {
	failed, succeeded := 0, 0
	for _, r := range results {
		if r["success"] == true {
			succeeded++
		} else {
			failed++
		}
	}
	status := http.StatusOK
	switch {
	case failed > 0 && succeeded > 0:
		status = http.StatusMultiStatus
	case failed > 0:
		status = http.StatusBadRequest
	}
	fakeSchemeJSON(w, status, map[string]any{"results": results})
}

func fakeFail(fieldID, schemeID, message string) fakeBulkResult {
	n, _ := strconv.Atoi(schemeID)
	return fakeBulkResult{"fieldId": fieldID, "schemeId": n, "success": false, "error": message}
}

func fakeOK(fieldID, schemeID string) fakeBulkResult {
	n, _ := strconv.Atoi(schemeID)
	return fakeBulkResult{"fieldId": fieldID, "schemeId": n, "success": true}
}

func (f *FakeFieldSchemes) associateFields(w http.ResponseWriter, body []byte) {
	var req map[string][]struct {
		SchemeIDs             []json.Number `json:"schemeIds"`
		RestrictedToWorkTypes []json.Number `json:"restrictedToWorkTypes"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	if len(req) > 100 {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The fieldIds must contain no more than 100 items."}})
		return
	}
	var results []fakeBulkResult
	for fieldID, items := range req {
		for _, item := range items {
			if item.RestrictedToWorkTypes != nil && len(item.RestrictedToWorkTypes) == 0 {
				fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The restrictedToWorkTypes cannot be empty."}})
				return
			}
			for _, sid := range item.SchemeIDs {
				results = append(results, f.associateLocked(fieldID, sid.String(), item.RestrictedToWorkTypes))
			}
		}
	}
	fakeBulkReply(w, results)
}

func (f *FakeFieldSchemes) associateLocked(fieldID, schemeID string, restrict []json.Number) fakeBulkResult {
	s := f.schemes[schemeID]
	if s == nil {
		return fakeFail(fieldID, schemeID, fmt.Sprintf("Scheme %s doesn't exist", schemeID))
	}
	def, ok := f.catalog[fieldID]
	if !ok || !slices.Contains(def.Ops, "ADD") {
		return fakeFail(fieldID, schemeID, fmt.Sprintf("Field %s doesn't exist", fieldID))
	}
	var types []string
	for _, t := range restrict {
		if !slices.Contains(f.workTypes, t.String()) {
			return fakeFail(fieldID, schemeID, fmt.Sprintf("Work types [%s] don't exist", t))
		}
		types = append(types, t.String())
	}
	if len(types) > 0 && !f.hasOp(fieldID, "REMOVE") {
		return fakeFail(fieldID, schemeID, fmt.Sprintf("Field %s cannot have associations removed", fieldID))
	}

	sf := s.Fields[fieldID]
	if sf == nil {
		sf = &fakeSchemeField{Params: def.Default, WorkTypes: map[string]FakeFieldParams{}}
		s.Fields[fieldID] = sf
	}

	switch {
	case len(types) == 0 && len(sf.RestrictedTo) > 0:
		// Everywhere again: defaults reset, differing entries stay.
		sf.RestrictedTo = nil
		sf.Params = FakeFieldParams{Required: def.Default.Required, Renderer: def.Default.Renderer}
		for t, p := range sf.WorkTypes {
			if fakeParamsEqual(fakeEffective(sf.Params, p), sf.Params) {
				delete(sf.WorkTypes, t)
			}
		}
	case len(types) > 0 && len(sf.RestrictedTo) == 0:
		entries := map[string]FakeFieldParams{}
		for _, t := range types {
			entries[t] = fakeEffective(sf.Params, sf.WorkTypes[t])
		}
		sf.RestrictedTo, sf.Params, sf.WorkTypes = types, FakeFieldParams{}, entries
	case len(types) > 0:
		entries := map[string]FakeFieldParams{}
		for _, t := range types {
			if p, ok := sf.WorkTypes[t]; ok {
				entries[t] = p
			} else {
				entries[t] = FakeFieldParams{Required: fakeBool(false), Renderer: def.Default.Renderer}
			}
		}
		sf.RestrictedTo, sf.WorkTypes = types, entries
	}
	return fakeOK(fieldID, schemeID)
}

// fakeEffective returns the defaults with an override's attributes in place.
func fakeEffective(defaults, override FakeFieldParams) FakeFieldParams {
	if override.Required != nil {
		defaults.Required = override.Required
	}
	if override.Description != nil {
		defaults.Description = override.Description
	}
	if override.Renderer != nil {
		defaults.Renderer = override.Renderer
	}
	return defaults
}

func fakeParamsEqual(a, b FakeFieldParams) bool {
	eqB := func(x, y *bool) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	eqS := func(x, y *string) bool {
		vx, vy := "", ""
		if x != nil {
			vx = *x
		}
		if y != nil {
			vy = *y
		}
		return vx == vy
	}
	return eqB(a.Required, b.Required) && eqS(a.Description, b.Description) && eqS(a.Renderer, b.Renderer)
}

func (f *FakeFieldSchemes) removeFields(w http.ResponseWriter, body []byte) {
	var req map[string]struct {
		SchemeIDs []json.Number `json:"schemeIds"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	var results []fakeBulkResult
	for fieldID, item := range req {
		for _, sid := range item.SchemeIDs {
			s := f.schemes[sid.String()]
			switch {
			case s == nil:
				results = append(results, fakeFail(fieldID, sid.String(), "Scheme doesn't exist"))
			case !f.hasOp(fieldID, "REMOVE"):
				results = append(results, fakeFail(fieldID, sid.String(), fmt.Sprintf("Field ID %s cannot have associations removed", fieldID)))
			case s.Fields[fieldID] == nil:
				results = append(results, fakeFail(fieldID, sid.String(), "Field is not associated"))
			default:
				delete(s.Fields, fieldID)
				results = append(results, fakeOK(fieldID, sid.String()))
			}
		}
	}
	fakeBulkReply(w, results)
}

type fakeParamsRequest struct {
	IsRequired   *bool   `json:"isRequired"`
	Description  *string `json:"description"`
	RendererType *string `json:"rendererType"`
}

// lockedChange returns the error Jira gives for a setting the field locks.
func (f *FakeFieldSchemes) lockedChange(fieldID string, p fakeParamsRequest) string {
	switch {
	case p.IsRequired != nil && !f.hasOp(fieldID, "CHANGE_REQUIRED"):
		return fmt.Sprintf("Field %s cannot have required changed", fieldID)
	case p.Description != nil && !f.hasOp(fieldID, "CHANGE_DESCRIPTION"):
		return fmt.Sprintf("Field %s cannot have description changed", fieldID)
	case p.RendererType != nil && !f.hasOp(fieldID, "CHANGE_RENDERER_TYPE"):
		return fmt.Sprintf("Field %s cannot have renderer type changed", fieldID)
	}
	return ""
}

func (f *FakeFieldSchemes) updateParameters(w http.ResponseWriter, body []byte) {
	var req map[string][]struct {
		SchemeIDs          []json.Number      `json:"schemeIds"`
		Parameters         *fakeParamsRequest `json:"parameters"`
		WorkTypeParameters []struct {
			WorkTypeID json.Number `json:"workTypeId"`
			fakeParamsRequest
		} `json:"workTypeParameters"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	if len(req) > 100 {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The fieldIds must contain no more than 100 items."}})
		return
	}
	var results []fakeBulkResult
	for fieldID, items := range req {
		for _, item := range items {
			for _, sid := range item.SchemeIDs {
				s := f.schemes[sid.String()]
				if s == nil || s.Fields[fieldID] == nil {
					results = append(results, fakeFail(fieldID, sid.String(), "The field is not associated with the scheme"))
					continue
				}
				sf := s.Fields[fieldID]
				if item.Parameters != nil {
					if msg := f.lockedChange(fieldID, *item.Parameters); msg != "" {
						results = append(results, fakeFail(fieldID, sid.String(), msg))
						continue
					}
					if len(sf.RestrictedTo) == 0 {
						sf.Params = fakeApply(sf.Params, *item.Parameters)
						for t, o := range sf.WorkTypes {
							sf.WorkTypes[t] = fakeDropDefaults(o, sf.Params)
						}
					}
				}
				failed := false
				for _, wt := range item.WorkTypeParameters {
					if msg := f.lockedChange(fieldID, wt.fakeParamsRequest); msg != "" {
						results = append(results, fakeFail(fieldID, sid.String(), msg))
						failed = true
						break
					}
					t := wt.WorkTypeID.String()
					if len(sf.RestrictedTo) > 0 {
						if !slices.Contains(sf.RestrictedTo, t) {
							continue
						}
						sf.WorkTypes[t] = fakeApply(sf.WorkTypes[t], wt.fakeParamsRequest)
						continue
					}
					o := fakeDropDefaults(fakeApply(sf.WorkTypes[t], wt.fakeParamsRequest), sf.Params)
					if (o == FakeFieldParams{}) {
						delete(sf.WorkTypes, t)
					} else {
						sf.WorkTypes[t] = o
					}
				}
				if !failed {
					results = append(results, fakeOK(fieldID, sid.String()))
				}
			}
		}
	}
	fakeBulkReply(w, results)
}

func fakeApply(p FakeFieldParams, req fakeParamsRequest) FakeFieldParams {
	if req.IsRequired != nil {
		p.Required = fakeBool(*req.IsRequired)
	}
	if req.Description != nil {
		p.Description = fakeString(*req.Description)
	}
	if req.RendererType != nil {
		p.Renderer = fakeString(*req.RendererType)
	}
	return p
}

// fakeDropDefaults drops override attributes that were just set equal to the
// defaults: Jira does not store such an override.
func fakeDropDefaults(o, defaults FakeFieldParams) FakeFieldParams {
	if o.Required != nil && defaults.Required != nil && *o.Required == *defaults.Required {
		o.Required = nil
	}
	return o
}

func (f *FakeFieldSchemes) removeParameters(w http.ResponseWriter, body []byte) {
	var req map[string][]struct {
		SchemeID    json.Number   `json:"schemeId"`
		WorkTypeIDs []json.Number `json:"workTypeIds"`
		Parameters  []string      `json:"parameters"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	count := 0
	for _, items := range req {
		for _, item := range items {
			count += len(item.WorkTypeIDs) * len(item.Parameters)
		}
	}
	if count > 100 {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"Request exceeds maximum number of parameters that can be removed 100"}})
		return
	}
	var results []fakeBulkResult
	for fieldID, items := range req {
		for _, item := range items {
			s := f.schemes[item.SchemeID.String()]
			if s == nil || s.Fields[fieldID] == nil {
				r := fakeFail(fieldID, item.SchemeID.String(), "")
				r["error"] = map[string]any{"code": "FIELD_IS_NOT_ASSOCIATED", "message": "The field is not associated with the scheme."}
				results = append(results, r)
				continue
			}
			sf := s.Fields[fieldID]
			for _, t := range item.WorkTypeIDs {
				o, ok := sf.WorkTypes[t.String()]
				if !ok {
					continue
				}
				for _, name := range item.Parameters {
					switch name {
					case "isRequired":
						o.Required = nil
					case "description":
						o.Description = nil
					case "rendererType":
						o.Renderer = nil
					}
				}
				if len(sf.RestrictedTo) == 0 && (o == FakeFieldParams{}) {
					delete(sf.WorkTypes, t.String())
				} else {
					sf.WorkTypes[t.String()] = o
				}
			}
			results = append(results, fakeOK(fieldID, item.SchemeID.String()))
		}
	}
	fakeBulkReply(w, results)
}

func (f *FakeFieldSchemes) listProjects(w http.ResponseWriter, r *http.Request) {
	ids := r.URL.Query()["projectId"]
	if len(ids) == 0 {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The projectId has to be provided."}})
		return
	}
	values := []any{}
	for _, id := range ids {
		if schemeID, ok := f.projects[id]; ok {
			p, _ := strconv.Atoi(id)
			s, _ := strconv.Atoi(schemeID)
			values = append(values, map[string]any{"projectId": p, "schemeId": s})
		}
	}
	fakeSchemePage(w, r, values)
}

func (f *FakeFieldSchemes) assignProjects(w http.ResponseWriter, body []byte) {
	var req map[string]struct {
		ProjectIDs []json.Number `json:"projectIds"`
	}
	if json.Unmarshal(body, &req) != nil {
		fakeSchemeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	var results []fakeBulkResult
	for schemeID, item := range req {
		for _, pid := range item.ProjectIDs {
			if _, ok := f.projects[pid.String()]; !ok {
				fakeSchemeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"The project was not found."}})
				return
			}
			s, _ := strconv.Atoi(schemeID)
			p, _ := strconv.Atoi(pid.String())
			if f.schemes[schemeID] == nil {
				results = append(results, fakeBulkResult{"projectId": p, "schemeId": s, "success": false,
					"error": fmt.Sprintf("Field scheme #%s doesn't exist", schemeID)})
				continue
			}
			f.projects[pid.String()] = schemeID
			results = append(results, fakeBulkResult{"projectId": p, "schemeId": s, "success": true})
		}
	}
	fakeBulkReply(w, results)
}
