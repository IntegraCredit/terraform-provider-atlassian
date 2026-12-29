package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// fakePriorityScheme is a priority scheme the fake holds.
type fakePriorityScheme struct {
	name, description, defaultPriority string
	isDefault                          bool
	priorities, projects               []string
}

// prioritySchemeMock is a fake of Jira's priority scheme API. Scheme 1 is
// the default priority scheme, with priorities 1 to 5 and project 10001.
// issues holds the priorities the issues of each project have. Like Jira,
// an update that removes priorities or adds projects needs an "in" mapping
// for each priority issues have that the scheme then lacks, and one that
// removes projects needs "out" mappings.
type prioritySchemeMock struct {
	mu      sync.Mutex
	t       *testing.T
	schemes map[string]*fakePriorityScheme
	issues  map[string][]string
	nextID  int
	// requests are the creates, updates and deletes Jira got, as
	// "METHOD path body".
	requests []string
}

func newPrioritySchemeMock(t *testing.T) *prioritySchemeMock {
	t.Helper()
	m := &prioritySchemeMock{
		t: t,
		schemes: map[string]*fakePriorityScheme{"1": {
			name: "Default priority scheme", defaultPriority: "3", isDefault: true,
			priorities: []string{"1", "2", "3", "4", "5"}, projects: []string{"10001"},
		}},
		issues: map[string][]string{"10001": {"5"}},
		nextID: 10100,
	}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return m
}

var prioritySchemeSubPath = regexp.MustCompile(`^/rest/api/3/priorityscheme/(\d+)(/priorities|/projects)?$`)

func (m *prioritySchemeMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	sub := prioritySchemeSubPath.FindStringSubmatch(r.URL.Path)

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priorityscheme":
		m.list(w, r)

	case r.Method == http.MethodGet && sub != nil && sub[2] != "":
		scheme, ok := m.schemes[sub[1]]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var values []map[string]string
		if sub[2] == "/priorities" {
			for _, id := range scheme.priorities {
				values = append(values, map[string]string{"id": id, "name": "P" + id})
			}
		} else {
			for _, id := range scheme.projects {
				values = append(values, map[string]string{"id": id, "key": "K" + id})
			}
		}
		writePage(w, values)

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/priorityscheme":
		m.create(w, r)

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/priorityscheme/mappings":
		m.mappings(w, r)

	case r.Method == http.MethodPut && sub != nil && sub[2] == "":
		m.update(w, r, sub[1])

	case r.Method == http.MethodDelete && sub != nil && sub[2] == "":
		m.requests = append(m.requests, "DELETE "+sub[1])
		scheme, ok := m.schemes[sub[1]]
		switch {
		case !ok:
			w.WriteHeader(http.StatusBadRequest)
		case len(scheme.projects) > 0:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorMessages":["The scheme has projects."]}`))
		default:
			delete(m.schemes, sub[1])
			w.WriteHeader(http.StatusNoContent)
		}

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/40":
		_, _ = w.Write([]byte(`{"id":"40","status":"COMPLETE"}`))

	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// writePage answers one page with all the values.
func writePage(w http.ResponseWriter, values interface{}) {
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"startAt": 0, "maxResults": 50, "isLast": true, "values": values,
	})
}

func (m *prioritySchemeMock) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	ids := make([]string, 0, len(m.schemes))
	for id := range m.schemes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var values []map[string]interface{}
	for _, id := range ids {
		scheme := m.schemes[id]
		if want := query.Get("schemeId"); want != "" && want != id {
			continue
		}
		if query.Get("onlyDefault") == "true" && !scheme.isDefault {
			continue
		}
		if name := query.Get("schemeName"); name != "" && !strings.Contains(scheme.name, name) {
			continue
		}
		values = append(values, map[string]interface{}{
			"id": id, "name": scheme.name, "description": scheme.description,
			"defaultPriorityId": scheme.defaultPriority, "isDefault": scheme.isDefault, "self": "x",
		})
	}
	writePage(w, values)
}

// read decodes a request body and records the request.
func (m *prioritySchemeMock) read(w http.ResponseWriter, r *http.Request, record string, v interface{}) bool {
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || json.Unmarshal(raw, v) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	if record != "" {
		m.requests = append(m.requests, record+" "+string(raw))
	}
	return true
}

func (m *prioritySchemeMock) create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name              string  `json:"name"`
		Description       string  `json:"description"`
		DefaultPriorityID int64   `json:"defaultPriorityId"`
		PriorityIDs       []int64 `json:"priorityIds"`
		ProjectIDs        []int64 `json:"projectIds"`
	}
	if !m.read(w, r, "POST", &body) {
		return
	}
	priorities := idStrings(body.PriorityIDs)
	defaultPriority := strconv.FormatInt(body.DefaultPriorityID, 10)
	if body.Name == "" || len(priorities) == 0 || !slices.Contains(priorities, defaultPriority) || len(body.ProjectIDs) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id := strconv.Itoa(m.nextID)
	m.nextID++
	m.schemes[id] = &fakePriorityScheme{name: body.Name, description: body.Description,
		defaultPriority: defaultPriority, priorities: priorities}
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
}

// fakeChanges are the add and remove lists of an update.
type fakeChanges struct {
	Add    *struct{ IDs []int64 } `json:"add"`
	Remove *struct{ IDs []int64 } `json:"remove"`
}

func (c *fakeChanges) lists() (add, remove []string) {
	if c == nil {
		return nil, nil
	}
	if c.Add != nil {
		add = idStrings(c.Add.IDs)
	}
	if c.Remove != nil {
		remove = idStrings(c.Remove.IDs)
	}
	return add, remove
}

// needed returns the priorities that need an "in" mapping when the scheme
// ends with the priorities and adds the projects: those issues of its
// projects have that it no longer has.
func (m *prioritySchemeMock) needed(scheme *fakePriorityScheme, priorities, addProjects []string) []string {
	var needed []string
	for _, project := range append(slices.Clone(scheme.projects), addProjects...) {
		for _, priority := range m.issues[project] {
			if !slices.Contains(priorities, priority) && !slices.Contains(needed, priority) {
				needed = append(needed, priority)
			}
		}
	}
	sort.Strings(needed)
	return needed
}

// applyIDs returns the IDs with add added and remove removed, sorted.
func applyIDs(ids, add, remove []string) []string {
	var result []string
	for _, id := range append(slices.Clone(ids), add...) {
		if !slices.Contains(remove, id) && !slices.Contains(result, id) {
			result = append(result, id)
		}
	}
	sort.Strings(result)
	return result
}

func (m *prioritySchemeMock) mappings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SchemeID   int64 `json:"schemeId"`
		Priorities *struct {
			Add    []int64 `json:"add"`
			Remove []int64 `json:"remove"`
		} `json:"priorities"`
		Projects *struct {
			Add []int64 `json:"add"`
		} `json:"projects"`
	}
	if !m.read(w, r, "", &body) {
		return
	}
	scheme, ok := m.schemes[strconv.FormatInt(body.SchemeID, 10)]
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	priorities := scheme.priorities
	if body.Priorities != nil {
		priorities = applyIDs(priorities, idStrings(body.Priorities.Add), idStrings(body.Priorities.Remove))
	}
	var addProjects []string
	if body.Projects != nil {
		addProjects = idStrings(body.Projects.Add)
	}
	var values []map[string]string
	for _, id := range m.needed(scheme, priorities, addProjects) {
		values = append(values, map[string]string{"id": id, "name": "P" + id})
	}
	writePage(w, values)
}

func (m *prioritySchemeMock) update(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Name              string                      `json:"name"`
		Description       string                      `json:"description"`
		DefaultPriorityID int64                       `json:"defaultPriorityId"`
		Priorities        *fakeChanges                `json:"priorities"`
		Projects          *fakeChanges                `json:"projects"`
		Mappings          map[string]map[string]int64 `json:"mappings"`
	}
	if !m.read(w, r, "PUT "+id, &body) {
		return
	}
	scheme, ok := m.schemes[id]
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	addPriorities, removePriorities := body.Priorities.lists()
	addProjects, removeProjects := body.Projects.lists()
	priorities := applyIDs(scheme.priorities, addPriorities, removePriorities)
	refuse := func(message string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string][]string{"errorMessages": {message}})
	}

	in, hasIn := body.Mappings["in"]
	if len(removePriorities) > 0 || len(addProjects) > 0 {
		if !hasIn {
			refuse("Please provide a value for the 'in' mappings object.")
			return
		}
		var keys []string
		for key := range in {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if needed := m.needed(scheme, priorities, addProjects); !slices.Equal(keys, needed) {
			refuse(fmt.Sprintf("The 'in' mappings are for %v, want %v.", keys, needed))
			return
		}
	}
	if _, hasOut := body.Mappings["out"]; len(removeProjects) > 0 && !hasOut {
		refuse("Please provide a value for the 'out' mappings object.")
		return
	}
	defaultPriority := strconv.FormatInt(body.DefaultPriorityID, 10)
	if !slices.Contains(priorities, defaultPriority) {
		refuse("The default priority is not in the scheme.")
		return
	}

	// Move projects from the scheme they were in, and their issues to the
	// mapped priorities.
	for _, project := range addProjects {
		for _, other := range m.schemes {
			other.projects = applyIDs(other.projects, nil, []string{project})
		}
	}
	scheme.name, scheme.description, scheme.defaultPriority = body.Name, body.Description, defaultPriority
	scheme.priorities = priorities
	scheme.projects = applyIDs(scheme.projects, addProjects, removeProjects)
	for _, project := range removeProjects {
		m.schemes["1"].projects = applyIDs(m.schemes["1"].projects, []string{project}, nil)
	}
	for project, used := range m.issues {
		if !slices.Contains(scheme.projects, project) {
			continue
		}
		for i, priority := range used {
			if target, ok := in[priority]; ok {
				used[i] = strconv.FormatInt(target, 10)
			}
		}
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"priorityScheme":{"id":"` + id + `"},"task":{"id":"40","status":"ENQUEUED"}}`))
}

// idStrings converts IDs to strings, sorted.
func idStrings(ids []int64) []string {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		result = append(result, strconv.FormatInt(id, 10))
	}
	sort.Strings(result)
	return result
}

// checkRequests checks the creates, updates and deletes Jira got.
func (m *prioritySchemeMock) checkRequests(want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !slices.Equal(m.requests, want) {
			return fmt.Errorf("requests =\n  %s\nwant\n  %s", strings.Join(m.requests, "\n  "), strings.Join(want, "\n  "))
		}
		return nil
	}
}

const prioritySchemeAddress = "atlassian_jira_priority_scheme.test"

func TestAccPrioritySchemeResource_basic(t *testing.T) {
	m := newPrioritySchemeMock(t)
	create := `POST {"name":"Team priorities","defaultPriorityId":2,"priorityIds":[1,2,3]}`
	update := `PUT 10100 {"name":"Team priorities v2","description":"For the team","defaultPriorityId":3,` +
		`"priorities":{"add":{"ids":[4]},"remove":{"ids":[1]}},"mappings":{"in":{}}}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             func(s *terraform.State) error { return m.checkRequests(create, update, "DELETE 10100")(s) },
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "2"
  priority_ids        = ["1", "2", "3"]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "id", "10100"),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "description", ""),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "3"),
					resource.TestCheckNoResourceAttr(prioritySchemeAddress, "project_ids"),
					m.checkRequests(create),
				),
			},
			{
				ResourceName:      prioritySchemeAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Removing priority 1, which no issue has, needs no mapping,
				// but Jira still wants the "in" mappings object.
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities v2"
  description         = "For the team"
  default_priority_id = "3"
  priority_ids        = ["2", "3", "4"]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "name", "Team priorities v2"),
					resource.TestCheckTypeSetElemAttr(prioritySchemeAddress, "priority_ids.*", "4"),
					m.checkRequests(create, update),
				),
			},
		},
	})
}

// TestAccPrioritySchemeResource_projects adds a project whose issues have a
// priority the scheme lacks, refuses to remove a priority issues have until
// in_mappings says where they go, and removes the project before the delete.
func TestAccPrioritySchemeResource_projects(t *testing.T) {
	m := newPrioritySchemeMock(t)
	config := func(priorities, mappings string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "2"
  priority_ids        = [%s]
  project_ids         = ["10001"]
  in_mappings         = {%s}
}
`, priorities, mappings)
	}
	create := `POST {"name":"Team priorities","defaultPriorityId":2,"priorityIds":[2,3]}`
	addProject := `PUT 10100 {"name":"Team priorities","description":"","defaultPriorityId":2,` +
		`"projects":{"add":{"ids":[10001]}},"mappings":{"in":{"5":3}}}`
	removePriority := `PUT 10100 {"name":"Team priorities","description":"","defaultPriorityId":2,` +
		`"priorities":{"remove":{"ids":[3]}},"mappings":{"in":{"3":2}}}`
	removeProject := `PUT 10100 {"name":"Team priorities","description":"","defaultPriorityId":2,` +
		`"projects":{"remove":{"ids":[10001]}},"mappings":{"out":{}}}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return m.checkRequests(create, addProject, removePriority, removeProject, "DELETE 10100")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config(`"2", "3"`, `"5" = "3"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr(prioritySchemeAddress, "project_ids.*", "10001"),
					m.checkRequests(create, addProject),
				),
			},
			{
				ResourceName:            prioritySchemeAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"in_mappings"},
			},
			{
				// The issue now has priority 3, which the change removes.
				Config:      config(`"2"`, `"5" = "2"`),
				ExpectError: regexp.MustCompile(`(?s)Priority mappings needed.*3 \(P3\)`),
			},
			{
				Config: config(`"2"`, `"5" = "2", "3" = "2"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "1"),
					m.checkRequests(create, addProject, removePriority),
				),
			},
		},
	})
}

func TestAccPrioritySchemeResource_disappears(t *testing.T) {
	m := newPrioritySchemeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "2"
  priority_ids        = ["2"]
}
`,
				Check: func(*terraform.State) error {
					m.mu.Lock()
					defer m.mu.Unlock()
					delete(m.schemes, "10100")
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccPrioritySchemeResource_invalidConfig(t *testing.T) {
	newPrioritySchemeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "1"
  priority_ids        = ["2", "3"]
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`default_priority_id 1 is not in priority_ids`),
			},
			{
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "2"
  priority_ids        = ["2", "3"]
  in_mappings         = { "5" = "4" }
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`priority 4, which is not in(\s+)priority_ids`),
			},
			{
				Config: `
resource "atlassian_jira_priority_scheme" "test" {
  name                = "Team priorities"
  default_priority_id = "2"
  priority_ids        = ["2", "High"]
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`must be a numeric ID`),
			},
		},
	})
}

func TestAccPrioritySchemeDataSource_basic(t *testing.T) {
	newPrioritySchemeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_priority_scheme" "test" { name = "Default priority scheme" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "id", "1"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "default_priority_id", "3"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "is_default", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "priority_ids.#", "5"),
					resource.TestCheckTypeSetElemAttr("data.atlassian_jira_priority_scheme.test", "project_ids.*", "10001"),
				),
			},
			{
				Config:      `data "atlassian_jira_priority_scheme" "test" { name = "Default" }`,
				ExpectError: regexp.MustCompile(`No priority scheme found with name "Default"`),
			},
		},
	})
}
