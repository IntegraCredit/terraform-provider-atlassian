package jira_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// priorityMock is a fake of Jira's priority API with one priority, 10100.
// Creating it puts it in the default priority scheme 1, whose default
// priority is 3, and deleting it answers 303 with a task, as Jira does.
type priorityMock struct {
	mu       sync.Mutex
	t        *testing.T
	exists   bool
	priority map[string]interface{}
	// bodies are the create and update bodies Jira got, in order.
	bodies   []map[string]interface{}
	deletes  int
	taskRead int
	// searches are the names the priority searches asked for.
	searches []string
	// inDefault is whether the default priority scheme holds 10100.
	inDefault bool
	// missingReads is how many reads of 10100 after a create answer 404.
	missingReads int
	// schemeUpdates are the bodies of the default scheme's updates.
	schemeUpdates []string
}

func newPriorityMock(t *testing.T) *priorityMock {
	t.Helper()
	m := &priorityMock{t: t}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return m
}

func (m *priorityMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/priority":
		body := m.decode(w, r)
		if body == nil {
			return
		}
		if body["name"] == nil || body["statusColor"] == nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorMessages":["name and statusColor are required"]}`))
			return
		}
		if body["avatarId"] == nil && body["iconUrl"] == nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorMessages":[],"errors":{"iconUrl and avatarId":"The avatarId and iconUrl are both not provided."}}`))
			return
		}
		m.exists = true
		m.inDefault = true
		m.priority = map[string]interface{}{"id": "10100", "self": "x", "description": "", "isDefault": false}
		m.apply(body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"10100"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priority/10100":
		if m.missingReads > 0 {
			m.missingReads--
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !m.exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(m.priority)

	case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/priority/10100":
		if !m.exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body := m.decode(w, r)
		if body == nil {
			return
		}
		m.apply(body)
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/priority/10100":
		m.deletes++
		if !m.exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if m.inDefault {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"errorMessages":["Priority is still in use."],"errors":{}}`))
			return
		}
		m.exists = false
		w.Header().Set("Location", "/rest/api/3/task/20")
		w.WriteHeader(http.StatusSeeOther)
		_, _ = w.Write([]byte(`{"id":"20","status":"ENQUEUED"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/20":
		m.taskRead++
		_, _ = w.Write([]byte(`{"id":"20","status":"COMPLETE"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priority/search" && r.URL.Query().Get("id") != "":
		schemes := ""
		if m.inDefault {
			schemes = `{"id":"1","name":"Default priority scheme"}`
		}
		if !m.exists || r.URL.Query().Get("id") != "10100" {
			_, _ = w.Write([]byte(`{"isLast":true,"values":[]}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"isLast":true,"values":[{"id":"10100","name":"Urgent","schemes":{"values":[%s]}}]}`, schemes)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priorityscheme":
		_, _ = w.Write([]byte(`{"isLast":true,"values":[{"id":"1","name":"Default priority scheme","defaultPriorityId":"3","isDefault":true}]}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priorityscheme/1/priorities":
		_, _ = w.Write([]byte(`{"isLast":true,"values":[{"id":"2","name":"High"},{"id":"3","name":"Medium"},{"id":"10100","name":"Urgent"}]}`))

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/priorityscheme/mappings":
		_, _ = w.Write([]byte(`{"isLast":true,"values":[{"id":"10100","name":"Urgent"}]}`))

	case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/priorityscheme/1":
		raw, _ := io.ReadAll(r.Body)
		m.schemeUpdates = append(m.schemeUpdates, string(raw))
		m.inDefault = false
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"task":{"id":"21"}}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/21":
		_, _ = w.Write([]byte(`{"id":"21","status":"COMPLETE"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priority/search":
		m.searches = append(m.searches, r.URL.Query().Get("priorityName"))
		_, _ = w.Write([]byte(`{"startAt":0,"maxResults":50,"total":2,"isLast":true,"values":[
  {"id":"10101","name":"Urgent later","statusColor":"#000000","iconUrl":"https://x/a.png"},
  {"id":"10100","name":"Urgent","description":"Drop everything","statusColor":"#d04437","iconUrl":"https://x/u.png","avatarId":10501}
]}`))

	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// decode reads a request body, records it, and answers 400 when it is not JSON.
func (m *priorityMock) decode(w http.ResponseWriter, r *http.Request) map[string]interface{} {
	var body map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	m.bodies = append(m.bodies, body)
	return body
}

// apply stores the values of a create or update body, the way Jira does.
func (m *priorityMock) apply(body map[string]interface{}) {
	for key, value := range body {
		m.priority[key] = value
	}
	if avatarID, ok := body["avatarId"]; ok {
		m.priority["iconUrl"] = fmt.Sprintf("https://x/avatar/%v", avatarID)
	}
}

// checkBody checks a body Jira got: the wanted keys and values, and no
// others.
func (m *priorityMock) checkBody(i int, want map[string]interface{}) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if i >= len(m.bodies) {
			return fmt.Errorf("Jira got %d bodies, want body %d", len(m.bodies), i)
		}
		got, _ := json.Marshal(m.bodies[i])
		wanted, _ := json.Marshal(want)
		if string(got) != string(wanted) {
			return fmt.Errorf("body %d = %s, want %s", i, got, wanted)
		}
		return nil
	}
}

// checkDeleted checks that the priority left the default priority scheme
// with the update, and was deleted with one task.
func (m *priorityMock) checkDeleted(wantUpdate string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.exists || m.deletes != 1 || m.taskRead != 1 {
			return fmt.Errorf("after destroy: exists %t, %d deletes, %d task reads; want gone, 1 and 1",
				m.exists, m.deletes, m.taskRead)
		}
		if len(m.schemeUpdates) != 1 || m.schemeUpdates[0] != wantUpdate {
			return fmt.Errorf("default scheme updates %q, want [%s]", m.schemeUpdates, wantUpdate)
		}
		return nil
	}
}

const priorityAddress = "atlassian_jira_priority.test"

// TestAccPriorityResource_replaceWith gives the issues of the deleted
// priority in the default scheme's projects the replace_with_id priority.
func TestAccPriorityResource_replaceWith(t *testing.T) {
	m := newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             m.checkDeleted(`{"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":2}}}`),
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority" "test" {
  name            = "Urgent"
  status_color    = "#d04437"
  avatar_id       = 10501
  replace_with_id = "2"
}
`,
				Check: resource.TestCheckResourceAttr(priorityAddress, "replace_with_id", "2"),
			},
			{
				ResourceName:            priorityAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"replace_with_id"},
			},
		},
	})
}

func TestAccPriorityResource_basic(t *testing.T) {
	m := newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		// The priority leaves the default scheme, its issues get the
		// scheme's default priority 3, and then it is deleted.
		CheckDestroy: m.checkDeleted(`{"priorities":{"remove":{"ids":[10100]}},"mappings":{"in":{"10100":3}}}`),
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority" "test" {
  name         = "Urgent"
  status_color = "#D04437"
  avatar_id    = 10501
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(priorityAddress, "id", "10100"),
					resource.TestCheckResourceAttr(priorityAddress, "name", "Urgent"),
					resource.TestCheckResourceAttr(priorityAddress, "description", ""),
					resource.TestCheckResourceAttr(priorityAddress, "status_color", "#D04437"),
					resource.TestCheckResourceAttr(priorityAddress, "avatar_id", "10501"),
					resource.TestCheckResourceAttr(priorityAddress, "icon_url", "https://x/avatar/10501"),
					// No description: the create leaves it out.
					m.checkBody(0, map[string]interface{}{"name": "Urgent", "statusColor": "#D04437", "avatarId": 10501}),
				),
			},
			{
				ResourceName:      priorityAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: `
resource "atlassian_jira_priority" "test" {
  name         = "Very urgent"
  description  = "Drop everything"
  status_color = "#ff0000"
  avatar_id    = 10502
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(priorityAddress, "id", "10100"),
					resource.TestCheckResourceAttr(priorityAddress, "name", "Very urgent"),
					resource.TestCheckResourceAttr(priorityAddress, "description", "Drop everything"),
					resource.TestCheckResourceAttr(priorityAddress, "status_color", "#ff0000"),
					resource.TestCheckResourceAttr(priorityAddress, "avatar_id", "10502"),
					resource.TestCheckResourceAttr(priorityAddress, "icon_url", "https://x/avatar/10502"),
					m.checkBody(1, map[string]interface{}{
						"name": "Very urgent", "description": "Drop everything", "statusColor": "#ff0000", "avatarId": 10502,
					}),
				),
			},
			{
				// Removing the description clears it in Jira.
				Config: `
resource "atlassian_jira_priority" "test" {
  name         = "Very urgent"
  status_color = "#ff0000"
  avatar_id    = 10502
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(priorityAddress, "description", ""),
					m.checkBody(2, map[string]interface{}{
						"name": "Very urgent", "description": "", "statusColor": "#ff0000", "avatarId": 10502,
					}),
				),
			},
		},
	})
}

// TestAccPriorityResource_statusColorCase keeps the configured spelling of
// the color Jira holds in another case, so the plan stays empty.
func TestAccPriorityResource_statusColorCase(t *testing.T) {
	m := newPriorityMock(t)
	config := `
resource "atlassian_jira_priority" "test" {
  name         = "Urgent"
  status_color = "#D04437"
  avatar_id    = 10501
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					m.mu.Lock()
					defer m.mu.Unlock()
					m.priority["statusColor"] = "#d04437"
					return nil
				},
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

func TestAccPriorityResource_disappears(t *testing.T) {
	m := newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority" "test" {
  name         = "Urgent"
  status_color = "#d04437"
  avatar_id    = 10501
}
`,
				Check: func(*terraform.State) error {
					m.mu.Lock()
					defer m.mu.Unlock()
					m.exists = false
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccPriorityResource_readBackFailure keeps a created priority that Jira
// does not find right after the create in state, tainted, so the next apply
// replaces it instead of creating a second priority with its name.
func TestAccPriorityResource_readBackFailure(t *testing.T) {
	m := newPriorityMock(t)
	m.missingReads = 1
	config := `
resource "atlassian_jira_priority" "test" {
  name         = "Urgent"
  status_color = "#d04437"
  avatar_id    = 10501
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`Priority 10100 was created and is tainted`),
			},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_priority.test", "id", "10100"),
					resource.TestCheckResourceAttrSet("atlassian_jira_priority.test", "icon_url"),
					func(*terraform.State) error {
						m.mu.Lock()
						defer m.mu.Unlock()
						if m.deletes != 1 || len(m.bodies) != 2 {
							return fmt.Errorf("%d deletes and %d creates, want the tainted priority replaced: 1 and 2",
								m.deletes, len(m.bodies))
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccPriorityResource_invalidStatusColor(t *testing.T) {
	newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_priority" "test" {
  name         = "Urgent"
  status_color = "red"
  avatar_id    = 10501
}
`,
				ExpectError: regexp.MustCompile(`must be a color such as`),
			},
		},
	})
}

func TestAccPriorityDataSource_basic(t *testing.T) {
	m := newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_priority" "test" { name = "Urgent" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "id", "10100"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "description", "Drop everything"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "status_color", "#d04437"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "icon_url", "https://x/u.png"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "avatar_id", "10501"),
					m.checkSearches("Urgent"),
				),
			},
		},
	})
}

// checkSearches checks that the priority searches, one or more, all asked
// for the name.
func (m *priorityMock) checkSearches(name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, got := range m.searches {
			if got != name {
				return fmt.Errorf("searched for %q, want %q", m.searches, name)
			}
		}
		if len(m.searches) == 0 {
			return fmt.Errorf("no priority search, want one for %q", name)
		}
		return nil
	}
}

// TestAccPriorityDataSource_notFound looks for the exact name among the
// priorities Jira's search answers.
func TestAccPriorityDataSource_notFound(t *testing.T) {
	newPriorityMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The search answers "Urgent later" and "Urgent"; neither is "Urgent lat".
				Config:      `data "atlassian_jira_priority" "test" { name = "Urgent lat" }`,
				ExpectError: regexp.MustCompile(`No priority found with name "Urgent lat"`),
			},
		},
	})
}
