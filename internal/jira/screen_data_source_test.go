package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func TestAccScreenDataSource_NotFound(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/rest/api/3/screens" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values": []map[string]interface{}{
					{"id": 10001, "name": "Default Screen", "description": "Default"},
				},
				"startAt":    0,
				"maxResults": 50,
				"total":      1,
				"isLast":     true,
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockServer.Close()

	t.Setenv("ATLASSIAN_URL", mockServer.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_screen" "test" { name = "NonExistentScreen" }`,
				ExpectError: regexp.MustCompile("Screen not found"),
			},
		},
	})
}

// newScreenTabsMockServer serves screens and their tabs. Like Jira, a new screen
// comes with one tab, and screen N gets tab N*10.
func newScreenTabsMockServer(t *testing.T, screens map[string]map[string]interface{}, tabs map[string][]map[string]interface{}) (*httptest.Server, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var nextID atomic.Int64
	nextID.Store(3000)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == "POST" && r.URL.Path == "/rest/api/3/screens":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id := nextID.Add(1)
			screenID := fmt.Sprintf("%d", id)
			screens[screenID] = screenJSON(id, body["name"], body["description"])
			tabs[screenID] = []map[string]interface{}{tabJSON(id*10, "Field Tab")}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(screens[screenID])

		case r.Method == "GET" && r.URL.Path == "/rest/api/3/screens":
			if r.URL.Query().Get("maxResults") == "" || r.URL.Query().Get("startAt") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			all := make([]map[string]interface{}, 0, len(screens))
			for _, s := range screens {
				all = append(all, s)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values":  all,
				"isLast":  true,
				"startAt": 0, "maxResults": 100, "total": len(all),
			})

		case r.Method == "GET" && isTabsListPath(r.URL.Path):
			screenID := strings.Split(strings.TrimPrefix(r.URL.Path, "/rest/api/3/screens/"), "/")[0]
			if _, ok := screens[screenID]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(tabs[screenID])

		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/rest/api/3/screens/"):
			screenID := strings.TrimPrefix(r.URL.Path, "/rest/api/3/screens/")
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			s, ok := screens[screenID]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			s["name"] = body["name"]
			s["description"] = body["description"]
			json.NewEncoder(w).Encode(s)

		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/rest/api/3/screens/"):
			screenID := strings.TrimPrefix(r.URL.Path, "/rest/api/3/screens/")
			delete(screens, screenID)
			delete(tabs, screenID)
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return server, &mu
}

// TestAccScreenDataSource_tabsOfNewScreen looks up a screen created in the same
// configuration and lists the tab Jira created with it.
func TestAccScreenDataSource_tabsOfNewScreen(t *testing.T) {
	screens := map[string]map[string]interface{}{}
	tabs := map[string][]map[string]interface{}{}
	_, mu := newScreenTabsMockServer(t, screens, tabs)

	config := func(name string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_screen" "test" {
  name = %q
}

data "atlassian_jira_screen" "test" {
  name = atlassian_jira_screen.test.name
}
`, name)
	}
	const ds = "data.atlassian_jira_screen.test"
	// The mock gives screen N the tab N*10.
	checkFirstTabIsJiras := func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources["atlassian_jira_screen.test"]
		if !ok {
			return fmt.Errorf("atlassian_jira_screen.test not found in state")
		}
		return resource.TestCheckResourceAttr(ds, "tabs.0.id", rs.Primary.ID+"0")(s)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			mu.Lock()
			defer mu.Unlock()
			if len(screens) != 0 {
				return fmt.Errorf("%d screens left after destroy", len(screens))
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("Tabs Screen"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(ds, "id", "atlassian_jira_screen.test", "id"),
					resource.TestCheckResourceAttr(ds, "name", "Tabs Screen"),
					resource.TestCheckResourceAttr(ds, "tabs.#", "1"),
					resource.TestCheckResourceAttr(ds, "tabs.0.name", "Field Tab"),
					checkFirstTabIsJiras,
				),
			},
			{
				// A rename does not change the tabs.
				Config: config("Renamed Tabs Screen"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "tabs.#", "1"),
					checkFirstTabIsJiras,
				),
			},
			{
				// Tabs added later follow in Jira's order.
				PreConfig: func() {
					mu.Lock()
					defer mu.Unlock()
					for id := range tabs {
						tabs[id] = append(tabs[id], tabJSON(1, "Added"))
					}
				},
				Config: config("Renamed Tabs Screen"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "tabs.#", "2"),
					checkFirstTabIsJiras,
					resource.TestCheckResourceAttr(ds, "tabs.1.id", "1"),
					resource.TestCheckResourceAttr(ds, "tabs.1.name", "Added"),
				),
			},
		},
	})
}

// TestAccScreenDataSource_byName looks up an existing screen by name.
func TestAccScreenDataSource_byName(t *testing.T) {
	screens := map[string]map[string]interface{}{
		"10001": screenJSON(10001, "Default Screen", "Default"),
		"10002": screenJSON(10002, "Other Screen", ""),
	}
	tabs := map[string][]map[string]interface{}{
		"10001": {tabJSON(10010, "Field Tab"), tabJSON(10011, "Details")},
		"10002": {tabJSON(10020, "Field Tab")},
	}
	newScreenTabsMockServer(t, screens, tabs)

	const ds = "data.atlassian_jira_screen.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_screen" "test" { name = "Default Screen" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "id", "10001"),
					resource.TestCheckResourceAttr(ds, "description", "Default"),
					resource.TestCheckResourceAttr(ds, "tabs.#", "2"),
					resource.TestCheckResourceAttr(ds, "tabs.0.id", "10010"),
					resource.TestCheckResourceAttr(ds, "tabs.0.name", "Field Tab"),
					resource.TestCheckResourceAttr(ds, "tabs.1.id", "10011"),
					resource.TestCheckResourceAttr(ds, "tabs.1.name", "Details"),
				),
			},
		},
	})
}
