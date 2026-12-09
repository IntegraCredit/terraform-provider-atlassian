package jira_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const (
	transitionsFixtureID   = "4d8f5a78-e5e2-4357-8757-5b04a3c719e7"
	transitionsFixtureName = "tf-test-workflow-transitions"
)

// newWorkflowFixtureServer serves testdata/workflow_bulk_read.json as an
// existing workflow: the bulk read finds it by ID or name, the bulk update
// changes it as Jira would, and DELETE removes it. The status lookup knows the
// fixture's statuses and one more, 10200.
func newWorkflowFixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	fixture, err := os.ReadFile("testdata/workflow_bulk_read.json")
	if err != nil {
		t.Fatalf("reading fixture: %s", err)
	}

	var doc struct {
		Statuses []map[string]interface{} `json:"statuses"`
	}
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatalf("decoding fixture: %s", err)
	}
	statuses := map[string]map[string]interface{}{
		"10200": {"id": "10200", "name": "Merged", "description": "", "statusCategory": "IN_PROGRESS"},
	}
	for _, s := range doc.Statuses {
		statuses[s["id"].(string)] = s
	}

	var mu sync.Mutex
	deleted := false
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
			var body struct {
				WorkflowIDs   []string `json:"workflowIds"`
				WorkflowNames []string `json:"workflowNames"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			named := slices.Contains(body.WorkflowIDs, transitionsFixtureID) ||
				slices.Contains(body.WorkflowNames, transitionsFixtureName)
			if deleted || !named {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(fixture) //nolint:errcheck

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/statuses":
			found := []map[string]interface{}{}
			for _, id := range r.URL.Query()["id"] {
				if st, ok := statuses[id]; ok {
					found = append(found, st)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(found) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/update/validation":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"errors":[]}`)) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/update":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			updated, err := jira.ApplyWorkflowUpdate(fixture, body)
			if err != nil {
				t.Errorf("applying update: %s", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fixture = updated
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"taskId":null}`)) //nolint:errcheck

		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/workflow/"+transitionsFixtureID:
			deleted = true
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
}

// transitionsFixtureConfig is the configuration that matches the fixture.
// doneName renames transition 31; name renames the workflow.
func transitionsFixtureConfig(name, doneName string) string {
	return transitionsFixtureConfigWith(name, doneName, `"10000", "3", "10002", "10100"`, "")
}

// transitionsFixtureMergedConfig adds status 10200 and transitions 41 into it
// and 51 out of it to the fixture's configuration.
func transitionsFixtureMergedConfig(doneName string) string {
	return transitionsFixtureConfigWith(transitionsFixtureName, doneName, mergedStatuses, mergedTransitions)
}

// mergedStatuses and mergedTransitions are the fixture's statuses with 10200
// added, and the transitions into and out of it.
const (
	mergedStatuses    = `"10000", "3", "10002", "10100", "10200"`
	mergedTransitions = `
    "41" = {
      name = "Merge"
      type = "DIRECTED"
      from = ["10100"]
      to   = "10200"
    }

    "51" = {
      name = "Ship"
      type = "DIRECTED"
      from = ["10200"]
      to   = "10002"
    }
`
)

// transitionsFixtureConfigWith is the fixture's configuration with the given
// statuses and more transitions.
func transitionsFixtureConfigWith(name, doneName, statuses, moreTransitions string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_workflow" "test" {
  name        = %q
  description = "Workflow with transitions"
  statuses    = [%s]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = "10000"
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "CREATE_ISSUES" }
      }]
      properties = { "jira.i18n.title" = "common.forms.create" }
    }

    "21" = {
      name        = "Request review"
      description = "Send for review"
      type        = "DIRECTED"
      from        = ["3"]
      to          = "10100"
      triggers = [{
        rule_key   = "system:pull-request-created-trigger"
        parameters = { enabled = "true" }
      }]
      conditions = {
        operation = "ALL"
        rules = [{
          rule_key = "system:restrict-issue-transition"
          parameters = {
            accountIds            = "allow-assignee"
            roleIds               = ""
            groupIds              = ""
            permissionKeys        = ""
            groupCustomFields     = ""
            allowUserCustomFields = ""
            denyUserCustomFields  = ""
          }
        }]
        groups = [{
          operation = "ANY"
          rules = [{
            rule_key = "system:restrict-issue-transition"
            parameters = {
              accountIds            = ""
              roleIds               = ""
              groupIds              = ""
              permissionKeys        = "RESOLVE_ISSUES"
              groupCustomFields     = ""
              allowUserCustomFields = ""
              denyUserCustomFields  = ""
            }
          }]
          groups = [{
            operation = "ALL"
            rules = [{
              rule_key = "system:restrict-issue-transition"
              parameters = {
                accountIds            = ""
                roleIds               = ""
                groupIds              = ""
                permissionKeys        = "CLOSE_ISSUES"
                groupCustomFields     = ""
                allowUserCustomFields = ""
                denyUserCustomFields  = ""
              }
            }]
          }]
        }]
      }
    }

    "31" = {
      name = %q
      type = "DIRECTED"
      from = ["3", "10100", "10000"]
      to   = "10002"
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "10000", mode = "replace" }
      }]
    }

    "11" = {
      name = "Open"
      type = "GLOBAL"
      to   = "10000"
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "", mode = "" }
      }]
    }
%s  }
}
`, name, statuses, doneName, moreTransitions)
}

// TestAccWorkflowResource_ImportTransitions imports an existing workflow with
// transitions, rules and three levels of conditions, by ID and by name, and
// checks that the matching configuration plans no changes. A changed
// transition and a new status each plan an in-place update, never a
// replacement, that applies and then plans no changes. A new name and a
// transition ID Jira would reject fail the plan.
func TestAccWorkflowResource_ImportTransitions(t *testing.T) {
	mockServer := newWorkflowFixtureServer(t)
	defer mockServer.Close()

	t.Setenv("ATLASSIAN_URL", mockServer.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	config := transitionsFixtureConfig(transitionsFixtureName, "Done")
	expectUpdate := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
	}
	renamed := transitionsFixtureConfig(transitionsFixtureName+"-renamed", "Done")
	badTransitionID := strings.Replace(config, `"11" = {`, `"open" = {`, 1)
	emptyConditions := strings.Replace(config, `name = "Done"`, "name = \"Done\"\n      conditions = { operation = \"ALL\" }", 1)
	explicitEmptyConditions := strings.Replace(config, `name = "Done"`,
		"name = \"Done\"\n      conditions = { operation = \"ALL\", rules = [], groups = [] }", 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return nil
		},
		Steps: []resource.TestStep{
			// Import into state, then plan the same configuration: no changes.
			{
				Config:             config,
				ResourceName:       address,
				ImportState:        true,
				ImportStateId:      transitionsFixtureName,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					attrs := states[0].Attributes
					for key, want := range map[string]string{
						"id":                    transitionsFixtureID,
						"version.number":        "4",
						"transitions.%":         "4",
						"transitions.21.to":     "10100",
						"transitions.31.from.#": "3",
						"transitions.21.conditions.groups.0.groups.0.rules.0.parameters.permissionKeys": "CLOSE_ISSUES",
					} {
						if attrs[key] != want {
							return fmt.Errorf("%s = %q, want %q", key, attrs[key], want)
						}
					}
					return nil
				},
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			// An import block by ID, then by name, plans the import and nothing
			// else. These steps plan against a copy of the state with the
			// workflow removed, so they need the import above.
			{
				Config:          config,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   transitionsFixtureID,
			},
			{
				Config:          config,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   transitionsFixtureName,
			},
			// A new name and a transition ID Jira rejects fail the plan.
			{
				Config:      renamed,
				ExpectError: regexp.MustCompile(`Renaming a workflow is not supported`),
			},
			{
				Config:      badTransitionID,
				ExpectError: regexp.MustCompile(`must be a transition ID`),
			},
			{
				Config:      emptyConditions,
				ExpectError: regexp.MustCompile(`Empty condition group`),
			},
			{
				Config:      explicitEmptyConditions,
				ExpectError: regexp.MustCompile(`Empty condition group`),
			},
			// A changed transition is an in-place update. Applied, it plans no changes.
			{
				Config:           transitionsFixtureConfig(transitionsFixtureName, "Finish"),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", transitionsFixtureID),
					resource.TestCheckResourceAttr(address, "transitions.31.name", "Finish"),
					resource.TestCheckResourceAttr(address, "version.number", "5"),
				),
			},
			{
				Config:   transitionsFixtureConfig(transitionsFixtureName, "Finish"),
				PlanOnly: true,
			},
			// So is a new status with transitions into and out of it.
			{
				Config:           transitionsFixtureMergedConfig("Finish"),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "statuses.#", "5"),
					resource.TestCheckResourceAttr(address, "statuses.4", "10200"),
					resource.TestCheckResourceAttr(address, "transitions.%", "6"),
					resource.TestCheckResourceAttr(address, "transitions.41.to", "10200"),
					resource.TestCheckResourceAttr(address, "transitions.51.from.0", "10200"),
					resource.TestCheckResourceAttr(address, "version.number", "6"),
				),
			},
			{
				Config:   transitionsFixtureMergedConfig("Finish"),
				PlanOnly: true,
			},
			// Leaving the transitions out of the configuration ignores them.
			{
				Config: `
resource "atlassian_jira_workflow" "test" {
  name        = "` + transitionsFixtureName + `"
  description = "Workflow with transitions"
  statuses    = ["10000", "3", "10002", "10100", "10200"]
}
`,
				PlanOnly: true,
			},
		},
	})
}

const createdTransitionsID = "c0ffee00-1111-4222-8333-444455556666"

// workflowCreateServer is Jira's side of creating a workflow with
// transitions: the status lookup, the bulk create and its validation, and
// then the bulk read, update and delete of the workflow it created. The status
// lookup knows the fixture's statuses, 10200, and any other ID as a status
// named after it.
type workflowCreateServer struct {
	*httptest.Server
	mu               sync.Mutex
	validationErrors []map[string]interface{}
	validations      int
	creates          int
	name             string
	doc              []byte
}

func newWorkflowCreateServer(t *testing.T, validationErrors []map[string]interface{}) *workflowCreateServer {
	t.Helper()
	fixture, err := os.ReadFile("testdata/workflow_bulk_read.json")
	if err != nil {
		t.Fatalf("reading fixture: %s", err)
	}
	var fixtureDoc struct {
		Statuses []map[string]interface{} `json:"statuses"`
	}
	if err := json.Unmarshal(fixture, &fixtureDoc); err != nil {
		t.Fatalf("decoding fixture: %s", err)
	}
	statuses := map[string]map[string]interface{}{
		"10200": {"id": "10200", "name": "Merged", "description": "", "statusCategory": "IN_PROGRESS"},
	}
	for _, s := range fixtureDoc.Statuses {
		statuses[s["id"].(string)] = s
	}

	s := &workflowCreateServer{validationErrors: validationErrors}
	if s.validationErrors == nil {
		s.validationErrors = []map[string]interface{}{}
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/statuses":
			found := []map[string]interface{}{}
			for _, id := range r.URL.Query()["id"] {
				st, ok := statuses[id]
				if !ok {
					st = map[string]interface{}{"id": id, "name": "Status " + id, "description": "", "statusCategory": "TODO"}
				}
				found = append(found, st)
			}
			json.NewEncoder(w).Encode(found) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/create/validation":
			s.validations++
			json.NewEncoder(w).Encode(map[string]interface{}{"errors": s.validationErrors}) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/create":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			doc, err := jira.ApplyWorkflowCreate(body, createdTransitionsID)
			if err != nil {
				t.Errorf("applying create: %s", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var created struct {
				Workflows []struct {
					Name string `json:"name"`
				} `json:"workflows"`
			}
			json.Unmarshal(body, &created) //nolint:errcheck
			s.creates++
			s.doc, s.name = doc, created.Workflows[0].Name
			json.NewEncoder(w).Encode(map[string]interface{}{ //nolint:errcheck
				"workflows": []interface{}{map[string]string{"id": createdTransitionsID, "name": s.name}},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
			var body struct {
				WorkflowIDs   []string `json:"workflowIds"`
				WorkflowNames []string `json:"workflowNames"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if s.doc == nil || !(slices.Contains(body.WorkflowIDs, createdTransitionsID) || slices.Contains(body.WorkflowNames, s.name)) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write(s.doc) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/update/validation":
			w.Write([]byte(`{"errors":[]}`)) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/update":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			updated, err := jira.ApplyWorkflowUpdate(s.doc, body)
			if err != nil {
				t.Errorf("applying update: %s", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			s.doc = updated
			w.Write([]byte(`{"taskId":null}`)) //nolint:errcheck

		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/3/workflow/"+createdTransitionsID:
			s.doc = nil
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// counts returns how many validations and creates the server has had.
func (s *workflowCreateServer) counts() (validations, creates int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validations, s.creates
}

// createdTransitionIDs lists the IDs of the created workflow's transitions as
// Jira holds them.
func (s *workflowCreateServer) createdTransitionIDs() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var doc struct {
		Workflows []struct {
			Transitions []struct {
				ID string `json:"id"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(s.doc, &doc); err != nil {
		return nil, err
	}
	var ids []string
	for _, t := range doc.Workflows[0].Transitions {
		ids = append(ids, t.ID)
	}
	return ids, nil
}

// TestAccWorkflowResource_createWithTransitions creates a copy of the fixture's
// workflow with one more status, transitions, rules and three levels of
// conditions included, in one apply. Jira validates the request first, the
// transitions keep their configured IDs, and the configuration then plans no
// changes, nor does an import of the workflow. A changed transition is then an
// in-place update.
func TestAccWorkflowResource_createWithTransitions(t *testing.T) {
	server := newWorkflowCreateServer(t, nil)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	const name = "tf-test-workflow-copy"
	config := transitionsFixtureConfigWith(name, "Done", mergedStatuses, mergedTransitions)
	renamedTransition := transitionsFixtureConfigWith(name, "Finish", mergedStatuses, mergedTransitions)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, creates := server.counts(); creates != 1 {
				return fmt.Errorf("Jira got %d creates, want 1", creates)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", createdTransitionsID),
					resource.TestCheckResourceAttr(address, "version.number", "0"),
					resource.TestCheckResourceAttr(address, "statuses.#", "5"),
					resource.TestCheckResourceAttr(address, "transitions.%", "6"),
					resource.TestCheckResourceAttr(address, "transitions.11.type", "GLOBAL"),
					resource.TestCheckResourceAttr(address, "transitions.31.from.#", "3"),
					resource.TestCheckResourceAttr(address, "transitions.41.to", "10200"),
					resource.TestCheckResourceAttr(address,
						"transitions.21.conditions.groups.0.groups.0.rules.0.parameters.permissionKeys", "CLOSE_ISSUES"),
					func(*terraform.State) error {
						if validations, creates := server.counts(); validations != 1 || creates != 1 {
							return fmt.Errorf("validations/creates = %d/%d, want 1/1", validations, creates)
						}
						ids, err := server.createdTransitionIDs()
						if err != nil {
							return err
						}
						if want := []string{"1", "11", "21", "31", "41", "51"}; !slices.Equal(ids, want) {
							return fmt.Errorf("created transition IDs %v, want %v", ids, want)
						}
						return nil
					},
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				Config:          config,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   createdTransitionsID,
			},
			{
				Config: renamedTransition,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", createdTransitionsID),
					resource.TestCheckResourceAttr(address, "transitions.31.name", "Finish"),
					resource.TestCheckResourceAttr(address, "version.number", "1"),
				),
			},
			{
				Config:   renamedTransition,
				PlanOnly: true,
			},
		},
	})
}

// TestAccWorkflowResource_createWithTransitionsRefused creates nothing when
// Jira's validation finds an error, and reports what Jira found.
func TestAccWorkflowResource_createWithTransitionsRefused(t *testing.T) {
	server := newWorkflowCreateServer(t, []map[string]interface{}{
		{"type": "TRANSITION", "code": "TRANSITION_REFERENCES_AN_UNKNOWN_STATUS_REFERENCE", "level": "ERROR",
			"message": "Transition references an unknown status.", "elementReference": map[string]string{"transitionId": "51"}},
	})
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: transitionsFixtureConfigWith("tf-test-workflow-copy", "Done", mergedStatuses, mergedTransitions),
				ExpectError: regexp.MustCompile(`(?s)Jira rejected the creation of workflow.*Nothing was created in Jira.*` +
					`transition 51: Transition references an unknown status`),
			},
		},
	})

	if validations, creates := server.counts(); validations != 1 || creates != 0 {
		t.Errorf("validations/creates = %d/%d, want 1/0", validations, creates)
	}
}

// storedDifferentlyConfig is a new workflow whose transition 11 has a
// system:restrict-issue-transition condition with the given parameters.
func storedDifferentlyConfig(parameters string) string {
	return fmt.Sprintf(`
locals {
  restrict_empty = {
    accountIds            = ""
    roleIds               = ""
    groupIds              = ""
    groupCustomFields     = ""
    allowUserCustomFields = ""
    denyUserCustomFields  = ""
  }
}

resource "atlassian_jira_workflow" "test" {
  name     = "tf-test-workflow-restrict"
  statuses = ["10000", "10002"]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = "10000"
    }

    "11" = {
      name = "Done"
      type = "DIRECTED"
      from = ["10000"]
      to   = "10002"
      conditions = {
        operation = "ALL"
        rules = [{
          rule_key   = "system:restrict-issue-transition"
          parameters = %s
        }]
      }
    }
  }
}
`, parameters)
}

// TestAccWorkflowResource_createStoredDifferently fails the apply when Jira
// stores a transition differently from the configuration: a restrict
// condition that lists only permissionKeys reads back with the other
// parameters, empty. The workflow is created and kept as tainted. Once the
// configuration lists what Jira stores, the next apply replaces it and then
// plans no changes.
func TestAccWorkflowResource_createStoredDifferently(t *testing.T) {
	server := newWorkflowCreateServer(t, nil)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	complete := storedDifferentlyConfig(`merge(local.restrict_empty, { permissionKeys = "TRANSITION_ISSUES" })`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, creates := server.counts(); creates != 2 {
				return fmt.Errorf("Jira got %d creates, want 2", creates)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: storedDifferentlyConfig(`{ permissionKeys = "TRANSITION_ISSUES" }`),
				ExpectError: regexp.MustCompile(`(?s)Jira stores the transitions of workflow.*` +
					`transition 11: conditions.*The workflow is tainted`),
			},
			{
				Config: complete,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", createdTransitionsID),
					resource.TestCheckResourceAttr(address, "transitions.11.conditions.rules.0.parameters.%", "7"),
				),
			},
			{
				Config:   complete,
				PlanOnly: true,
			},
		},
	})
}

// largeWorkflowConfig is a new workflow of 14 statuses, 20001 to 20014: an
// initial transition into the first, a transition forward from each of the
// first 12 to the next and one back, and a global transition into the last.
func largeWorkflowConfig(name string) string {
	var statuses, transitions strings.Builder
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&statuses, "%q, ", fmt.Sprint(20000+i))
	}
	transitions.WriteString(`
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = "20001"
    }
`)
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&transitions, `
    "%d" = {
      name = "Forward %d"
      type = "DIRECTED"
      from = ["%d"]
      to   = "%d"
    }

    "%d" = {
      name = "Back %d"
      type = "DIRECTED"
      from = ["%d"]
      to   = "%d"
    }
`, 100+10*i, i, 20000+i, 20001+i, 300+10*i, i, 20001+i, 20000+i)
	}
	transitions.WriteString(`
    "500" = {
      name = "Canceled"
      type = "GLOBAL"
      to   = "20014"
    }
`)
	return fmt.Sprintf(`
resource "atlassian_jira_workflow" "test" {
  name     = %q
  statuses = [%s]

  transitions = {%s  }
}
`, name, statuses.String(), transitions.String())
}

// TestAccWorkflowResource_createLargeWithTransitions creates a workflow of 14
// statuses with back-edges and a global transition in one apply, and plans no
// changes afterwards.
func TestAccWorkflowResource_createLargeWithTransitions(t *testing.T) {
	server := newWorkflowCreateServer(t, nil)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	config := largeWorkflowConfig("tf-test-workflow-large")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "statuses.#", "14"),
					resource.TestCheckResourceAttr(address, "transitions.%", "26"),
					resource.TestCheckResourceAttr(address, "transitions.500.type", "GLOBAL"),
					resource.TestCheckResourceAttr(address, "transitions.420.from.0", "20013"),
					resource.TestCheckResourceAttr(address, "transitions.420.to", "20012"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}
