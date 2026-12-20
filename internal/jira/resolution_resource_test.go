package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// resolutionMock is a fake of Jira's resolution API with one managed
// resolution, 10100, next to Done (10000), the default, and Won't Do (10001).
type resolutionMock struct {
	mu          sync.Mutex
	t           *testing.T
	exists      bool
	name        string
	description string
	// bodies are the create and update bodies Jira got, in order.
	bodies []string
	// replacedWith is the replaceWith of the delete, "" before it.
	replacedWith string
	taskRead     int
}

func newResolutionMock(t *testing.T) *resolutionMock {
	t.Helper()
	m := &resolutionMock{t: t}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return m
}

func (m *resolutionMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/resolution":
		var body struct {
			Name        string  `json:"name"`
			Description *string `json:"description"`
		}
		if !m.decode(w, r, &body) {
			return
		}
		m.exists, m.name, m.description = true, body.Name, ""
		if body.Description != nil {
			m.description = *body.Description
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"10100"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/resolution/10100":
		if !m.exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id": "10100", "name": m.name, "description": m.description, "self": "x",
		})

	case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/resolution/10100":
		var body struct {
			Name        string  `json:"name"`
			Description *string `json:"description"`
		}
		if !m.decode(w, r, &body) {
			return
		}
		if body.Name == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.name = body.Name
		if body.Description != nil {
			m.description = *body.Description
		}
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/resolution/10100":
		replaceWith := r.URL.Query().Get("replaceWith")
		if replaceWith == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorMessages":["replaceWith is required"]}`))
			return
		}
		if !m.exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.exists, m.replacedWith = false, replaceWith
		w.Header().Set("Location", "/rest/api/3/task/30")
		w.WriteHeader(http.StatusSeeOther)
		_, _ = w.Write([]byte(`{"id":"30","status":"ENQUEUED"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/30":
		m.taskRead++
		_, _ = w.Write([]byte(`{"id":"30","status":"COMPLETE"}`))

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/resolution/search":
		values := []map[string]interface{}{{"id": "10000", "name": "Done", "description": "Work is done", "default": true}}
		if r.URL.Query().Get("onlyDefault") != "true" {
			values = append(values, map[string]interface{}{"id": "10001", "name": "Won't Do", "default": false})
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"startAt": 0, "maxResults": 50, "total": len(values), "isLast": true, "values": values,
		})

	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// decode reads and records a request body, and answers 400 when it is not JSON.
func (m *resolutionMock) decode(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || json.Unmarshal(raw, v) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	m.bodies = append(m.bodies, string(raw))
	return true
}

// checkBodies checks the create and update bodies Jira got.
func (m *resolutionMock) checkBodies(want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if fmt.Sprint(m.bodies) != fmt.Sprint(want) {
			return fmt.Errorf("bodies = %q, want %q", m.bodies, want)
		}
		return nil
	}
}

// checkDeleted checks that the delete replaced the resolution with the ID
// and waited for its task.
func (m *resolutionMock) checkDeleted(replacement string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.exists || m.replacedWith != replacement || m.taskRead != 1 {
			return fmt.Errorf("after destroy: exists %t, replaced with %q, %d task reads; want gone, %q, 1",
				m.exists, m.replacedWith, m.taskRead, replacement)
		}
		return nil
	}
}

const resolutionAddress = "atlassian_jira_resolution.test"

func TestAccResolutionResource_basic(t *testing.T) {
	m := newResolutionMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             func(s *terraform.State) error { return m.checkDeleted("10001")(s) },
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_resolution" "test" {
  name = "Duplicate"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resolutionAddress, "id", "10100"),
					resource.TestCheckResourceAttr(resolutionAddress, "name", "Duplicate"),
					resource.TestCheckResourceAttr(resolutionAddress, "description", ""),
					resource.TestCheckNoResourceAttr(resolutionAddress, "replace_with_id"),
					m.checkBodies(`{"name":"Duplicate"}`),
				),
			},
			{
				ResourceName:      resolutionAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: `
resource "atlassian_jira_resolution" "test" {
  name        = "Duplicated"
  description = "The issue repeats another"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resolutionAddress, "name", "Duplicated"),
					resource.TestCheckResourceAttr(resolutionAddress, "description", "The issue repeats another"),
					m.checkBodies(`{"name":"Duplicate"}`, `{"name":"Duplicated","description":"The issue repeats another"}`),
				),
			},
			{
				// A change to replace_with_id alone sends nothing to Jira;
				// the destroy uses it.
				Config: `
resource "atlassian_jira_resolution" "test" {
  name            = "Duplicated"
  description     = "The issue repeats another"
  replace_with_id = "10001"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resolutionAddress, "replace_with_id", "10001"),
					m.checkBodies(`{"name":"Duplicate"}`, `{"name":"Duplicated","description":"The issue repeats another"}`),
				),
			},
			{
				// Removing the description clears it in Jira.
				Config: `
resource "atlassian_jira_resolution" "test" {
  name            = "Duplicated"
  replace_with_id = "10001"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resolutionAddress, "description", ""),
					m.checkBodies(`{"name":"Duplicate"}`, `{"name":"Duplicated","description":"The issue repeats another"}`,
						`{"name":"Duplicated","description":""}`),
				),
			},
		},
	})
}

// TestAccResolutionResource_defaultReplacement gives the issues of a deleted
// resolution Jira's default resolution when replace_with_id is unset.
func TestAccResolutionResource_defaultReplacement(t *testing.T) {
	m := newResolutionMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             func(s *terraform.State) error { return m.checkDeleted("10000")(s) },
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_resolution" "test" {
  name = "Duplicate"
}
`,
			},
		},
	})
}

func TestAccResolutionResource_disappears(t *testing.T) {
	m := newResolutionMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_resolution" "test" {
  name = "Duplicate"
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

func TestAccResolutionDataSource_basic(t *testing.T) {
	newResolutionMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
data "atlassian_jira_resolution" "done" { name = "Done" }
data "atlassian_jira_resolution" "wont_do" { name = "Won't Do" }
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.done", "id", "10000"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.done", "description", "Work is done"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.done", "is_default", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.wont_do", "id", "10001"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.wont_do", "is_default", "false"),
				),
			},
		},
	})
}

func TestAccResolutionDataSource_notFound(t *testing.T) {
	newResolutionMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_resolution" "test" { name = "done" }`,
				ExpectError: regexp.MustCompile(`No resolution found with name "done"`),
			},
		},
	})
}
