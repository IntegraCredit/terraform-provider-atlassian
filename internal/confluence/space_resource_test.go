package confluence_test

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

// spaceMock is a fake of Confluence's space API with one space, 196611. As
// Confluence does, it answers 410 to the removed v1 space read and returns a
// description only to a request that names its format.
type spaceMock struct {
	mu                             sync.Mutex
	t                              *testing.T
	key, name, description, status string // status is "" when there is no space
}

func newSpaceMock(t *testing.T) *spaceMock {
	t.Helper()
	m := &spaceMock{t: t}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@example.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return m
}

func (m *spaceMock) setStatus(status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = status
}

func (m *spaceMock) space(r *http.Request) map[string]any {
	description := map[string]any{}
	if r.URL.Query().Get("description-format") == "plain" {
		description["plain"] = map[string]any{"representation": "plain", "value": m.description}
	}
	return map[string]any{"id": "196611", "key": m.key, "name": m.name, "status": m.status, "description": description}
}

func (m *spaceMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	v1Path := "/wiki/rest/api/space/" + m.key
	switch r.Method + " " + r.URL.Path {
	case "POST /wiki/api/v2/spaces":
		var body struct {
			Key, Name   string
			Description struct{ Value, Representation string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Description.Representation != "plain" {
			m.t.Errorf("create body = %+v (%v), want a plain description", body, err)
		}
		m.key, m.name, m.description, m.status = body.Key, body.Name, body.Description.Value, "current"
		_ = json.NewEncoder(w).Encode(m.space(r))

	case "GET /wiki/api/v2/spaces/196611":
		if m.status == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(m.space(r))

	case "GET /wiki/api/v2/spaces":
		results := []any{}
		keys := r.URL.Query().Get("keys")
		if keys == "" {
			m.t.Errorf("space search %s has no keys", r.URL)
		}
		if m.status != "" && keys == m.key {
			results = append(results, m.space(r))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results, "_links": map[string]any{}})

	case "PUT " + v1Path:
		var body struct {
			Key, Name   string
			Description struct {
				Plain struct{ Value, Representation string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Key != m.key {
			m.t.Errorf("update body = %+v (%v), want key %s", body, err, m.key)
		}
		m.name, m.description = body.Name, body.Description.Plain.Value
		_, _ = w.Write([]byte(`{}`))

	case "DELETE " + v1Path:
		if m.status == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.status = ""
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"7","links":{"status":"/rest/api/longtask/7"}}`))

	case "GET /wiki/rest/api/longtask/7":
		_, _ = w.Write([]byte(`{"id":"7","finished":true,"successful":true,"percentageComplete":100}`))

	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusGone)
	}
}

func (m *spaceMock) checkDestroyed(*terraform.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status != "" {
		return fmt.Errorf("space %s still exists", m.key)
	}
	return nil
}

func TestAccConfluenceSpaceResource_basic(t *testing.T) {
	m := newSpaceMock(t)
	const name, data = "atlassian_confluence_space.test", "data.atlassian_confluence_space.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             m.checkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testConfluenceSpaceConfig("TFMOCK", "Mock", "First") + `
data "atlassian_confluence_space" "test" {
  key = atlassian_confluence_space.test.key
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "196611"),
					resource.TestCheckResourceAttr(name, "description", "First"),
					resource.TestCheckResourceAttr(data, "id", "196611"),
					resource.TestCheckResourceAttr(data, "name", "Mock"),
					resource.TestCheckResourceAttr(data, "description", "First"),
				),
			},
			{
				Config: testConfluenceSpaceConfig("TFMOCK", "Mock updated", "Second"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "name", "Mock updated"),
					resource.TestCheckResourceAttr(name, "description", "Second"),
				),
			},
			{ResourceName: name, ImportState: true, ImportStateVerify: true},
		},
	})
}

// A space deleted or moved to the trash outside Terraform leaves the state.
func TestAccConfluenceSpaceResource_disappears(t *testing.T) {
	for _, status := range []string{"", "trashed"} {
		t.Run("status "+status, func(t *testing.T) {
			m := newSpaceMock(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: testConfluenceSpaceConfig("TFMOCK", "Mock", ""),
					Check: func(*terraform.State) error {
						m.setStatus(status)
						return nil
					},
					ExpectNonEmptyPlan: true,
				}},
			})
		})
	}
}

func TestAccConfluenceSpaceDataSource_notFound(t *testing.T) {
	newSpaceMock(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      `data "atlassian_confluence_space" "test" { key = "NOPE" }`,
			ExpectError: regexp.MustCompile(`No Confluence space found with key "NOPE"`),
		}},
	})
}
