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

// issueLinkTypeMock is a fake of Jira's issue link type API with one managed
// link type, 10100, next to Blocks (10000).
type issueLinkTypeMock struct {
	mu       sync.Mutex
	t        *testing.T
	linkType map[string]string
	// bodies are the create and update bodies Jira got, in order.
	bodies []string
}

func newIssueLinkTypeMock(t *testing.T) *issueLinkTypeMock {
	t.Helper()
	m := &issueLinkTypeMock{t: t}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return m
}

func (m *issueLinkTypeMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issueLinkType":
		body := m.decode(w, r)
		if body == nil {
			return
		}
		if body["name"] == "" || body["inward"] == "" || body["outward"] == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.linkType = map[string]string{"id": "10100", "self": "x",
			"name": body["name"], "inward": body["inward"], "outward": body["outward"]}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(m.linkType)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issueLinkType/10100":
		if m.linkType == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(m.linkType)

	case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/issueLinkType/10100":
		if m.linkType == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body := m.decode(w, r)
		if body == nil {
			return
		}
		for _, key := range []string{"name", "inward", "outward"} {
			m.linkType[key] = body[key]
		}
		_ = json.NewEncoder(w).Encode(m.linkType)

	case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/issueLinkType/10100":
		if m.linkType == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.linkType = nil
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issueLinkType":
		types := []map[string]string{{"id": "10000", "name": "Blocks", "inward": "is blocked by", "outward": "blocks"}}
		if m.linkType != nil {
			types = append(types, m.linkType)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"issueLinkTypes": types})

	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// decode reads and records a request body, and answers 400 when it is not JSON.
func (m *issueLinkTypeMock) decode(w http.ResponseWriter, r *http.Request) map[string]string {
	var raw json.RawMessage
	var body map[string]string
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || json.Unmarshal(raw, &body) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	m.bodies = append(m.bodies, string(raw))
	return body
}

// checkBodies checks the create and update bodies Jira got.
func (m *issueLinkTypeMock) checkBodies(want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if fmt.Sprint(m.bodies) != fmt.Sprint(want) {
			return fmt.Errorf("bodies = %q, want %q", m.bodies, want)
		}
		return nil
	}
}

const issueLinkTypeAddress = "atlassian_jira_issue_link_type.test"

func TestAccIssueLinkTypeResource_basic(t *testing.T) {
	m := newIssueLinkTypeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.linkType != nil {
				return fmt.Errorf("issue link type 10100 still exists")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_issue_link_type" "test" {
  name    = "Depends"
  inward  = "is needed by"
  outward = "depends on"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "id", "10100"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "name", "Depends"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "inward", "is needed by"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "outward", "depends on"),
					m.checkBodies(`{"name":"Depends","inward":"is needed by","outward":"depends on"}`),
				),
			},
			{
				ResourceName:      issueLinkTypeAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: `
resource "atlassian_jira_issue_link_type" "test" {
  name    = "Dependency"
  inward  = "is required by"
  outward = "requires"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "id", "10100"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "name", "Dependency"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "inward", "is required by"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "outward", "requires"),
					m.checkBodies(`{"name":"Depends","inward":"is needed by","outward":"depends on"}`,
						`{"name":"Dependency","inward":"is required by","outward":"requires"}`),
				),
			},
		},
	})
}

func TestAccIssueLinkTypeResource_disappears(t *testing.T) {
	m := newIssueLinkTypeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_issue_link_type" "test" {
  name    = "Depends"
  inward  = "is needed by"
  outward = "depends on"
}
`,
				Check: func(*terraform.State) error {
					m.mu.Lock()
					defer m.mu.Unlock()
					m.linkType = nil
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccIssueLinkTypeDataSource_basic(t *testing.T) {
	newIssueLinkTypeMock(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_issue_link_type" "test" { name = "Blocks" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_issue_link_type.test", "id", "10000"),
					resource.TestCheckResourceAttr("data.atlassian_jira_issue_link_type.test", "inward", "is blocked by"),
					resource.TestCheckResourceAttr("data.atlassian_jira_issue_link_type.test", "outward", "blocks"),
				),
			},
			{
				Config:      `data "atlassian_jira_issue_link_type" "test" { name = "blocks" }`,
				ExpectError: regexp.MustCompile(`No issue link type found with name "blocks"`),
			},
		},
	})
}
