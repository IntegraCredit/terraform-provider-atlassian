package jira_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// transitionsTestStatus is a status the test creates with Terraform and then
// uses in a workflow it creates through the API.
type transitionsTestStatus struct {
	address  string
	name     string
	category string
	id       string
}

// restrictParams returns the parameters of a system:restrict-issue-transition
// condition that checks one permission, with the empty values Jira stores.
func restrictParams(permission string) map[string]string {
	return map[string]string{
		"accountIds":            "",
		"roleIds":               "",
		"groupIds":              "",
		"permissionKeys":        permission,
		"groupCustomFields":     "",
		"allowUserCustomFields": "",
		"denyUserCustomFields":  "",
	}
}

// createTransitionsTestWorkflow creates, through the bulk create API, a
// workflow with an initial, two directed and one global transition, with
// validators, post functions, properties and three levels of conditions. It
// lays the statuses out in a row and gives transition 21's arrow from todo
// its ports, which the provider does not manage but must keep.
func createTransitionsTestWorkflow(name, description string, todo, doing, done transitionsTestStatus) (string, error) {
	client, err := testutil.SweepClient()
	if err != nil {
		return "", err
	}

	rule := func(key string, params map[string]string) map[string]interface{} {
		return map[string]interface{}{"ruleKey": key, "parameters": params}
	}
	noRules := []interface{}{}
	statuses := []transitionsTestStatus{todo, doing, done}
	statusDefs := make([]map[string]interface{}, len(statuses))
	statusRefs := make([]map[string]interface{}, len(statuses))
	for i, s := range statuses {
		statusDefs[i] = map[string]interface{}{
			"id": s.id, "name": s.name, "description": "", "statusCategory": s.category, "statusReference": s.id,
		}
		statusRefs[i] = map[string]interface{}{
			"statusReference": s.id, "properties": map[string]string{},
			"layout": map[string]float64{"x": float64(250 * i), "y": 0},
		}
	}

	body := map[string]interface{}{
		"scope":    map[string]string{"type": "GLOBAL"},
		"statuses": statusDefs,
		"workflows": []interface{}{map[string]interface{}{
			"name":             name,
			"description":      description,
			"startPointLayout": map[string]float64{"x": 0, "y": -100},
			"statuses":         statusRefs,
			"transitions": []interface{}{
				map[string]interface{}{
					"id": "1", "name": "Create", "type": "INITIAL", "toStatusReference": todo.id,
					"links":      []interface{}{},
					"validators": []interface{}{rule("system:check-permission-validator", map[string]string{"permissionKey": "CREATE_ISSUES"})},
					"actions":    noRules, "triggers": noRules, "properties": map[string]string{},
				},
				map[string]interface{}{
					"id": "11", "name": "Start progress", "type": "DIRECTED", "toStatusReference": doing.id,
					"links": []interface{}{map[string]string{"fromStatusReference": todo.id}},
					"conditions": map[string]interface{}{
						"operation":  "ALL",
						"conditions": []interface{}{rule("system:restrict-issue-transition", restrictParams("TRANSITION_ISSUES"))},
						"conditionGroups": []interface{}{map[string]interface{}{
							"operation":  "ANY",
							"conditions": []interface{}{rule("system:restrict-issue-transition", restrictParams("RESOLVE_ISSUES"))},
							"conditionGroups": []interface{}{map[string]interface{}{
								"operation":       "ALL",
								"conditions":      []interface{}{rule("system:restrict-issue-transition", restrictParams("CLOSE_ISSUES"))},
								"conditionGroups": []interface{}{},
							}},
						}},
					},
					"validators": noRules, "actions": noRules, "triggers": noRules,
					"properties": map[string]string{"tf-acc-test.marker": "start"},
				},
				map[string]interface{}{
					"id": "21", "name": "Done", "type": "DIRECTED", "toStatusReference": done.id,
					"links": []interface{}{
						map[string]interface{}{"fromStatusReference": todo.id, "fromPort": 2, "toPort": 6},
						map[string]string{"fromStatusReference": doing.id},
					},
					"validators": []interface{}{rule("system:check-permission-validator", map[string]string{"permissionKey": "RESOLVE_ISSUES"})},
					"actions":    []interface{}{rule("system:update-field", map[string]string{"field": "resolution", "value": "10000", "mode": "replace"})},
					"triggers":   noRules, "properties": map[string]string{},
				},
				map[string]interface{}{
					"id": "31", "name": "Reopen", "description": "Back to the start", "type": "GLOBAL", "toStatusReference": todo.id,
					"links":      []interface{}{},
					"validators": noRules,
					"actions":    []interface{}{rule("system:update-field", map[string]string{"field": "resolution", "value": "", "mode": ""})},
					"triggers":   noRules, "properties": map[string]string{},
				},
			},
		}},
	}

	var result struct {
		Workflows []struct {
			ID string `json:"id"`
		} `json:"workflows"`
	}
	if err := client.Post(context.Background(), "/rest/api/3/workflows/create", body, &result); err != nil {
		return "", fmt.Errorf("creating workflow %q: %w", name, err)
	}
	if len(result.Workflows) != 1 || result.Workflows[0].ID == "" {
		return "", fmt.Errorf("creating workflow %q: got %d workflows", name, len(result.Workflows))
	}
	return result.Workflows[0].ID, nil
}

// transitionsTestStatusesConfig creates the statuses one at a time: Jira
// answers 409 "Failed to acquire lock" to statuses created in parallel.
func transitionsTestStatusesConfig(name string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_status" "todo" {
  name            = "%[1]s-todo"
  description     = ""
  status_category = "TODO"
}

resource "atlassian_jira_status" "doing" {
  name            = "%[1]s-doing"
  description     = ""
  status_category = "IN_PROGRESS"
  depends_on      = [atlassian_jira_status.todo]
}

resource "atlassian_jira_status" "done" {
  name            = "%[1]s-done"
  description     = ""
  status_category = "DONE"
  depends_on      = [atlassian_jira_status.doing]
}
`, name)
}

// transitionsTestWorkflowConfig is the configuration that matches the workflow
// createTransitionsTestWorkflow creates.
func transitionsTestWorkflowConfig(name, description string) string {
	return transitionsTestStatusesConfig(name) + transitionsTestWorkflowBlock(name, description, "", "")
}

// transitionsTestWorkflowBlock is the workflow createTransitionsTestWorkflow
// creates, with more statuses and transitions added to its lists.
func transitionsTestWorkflowBlock(name, description, moreStatuses, moreTransitions string) string {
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
  name        = %[1]q
  description = %[2]q
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.doing.id,
    atlassian_jira_status.done.id,
%[3]s  ]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "CREATE_ISSUES" }
      }]
    }

    "11" = {
      name = "Start progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.doing.id
      conditions = {
        operation = "ALL"
        rules = [{
          rule_key   = "system:restrict-issue-transition"
          parameters = merge(local.restrict_empty, { permissionKeys = "TRANSITION_ISSUES" })
        }]
        groups = [{
          operation = "ANY"
          rules = [{
            rule_key   = "system:restrict-issue-transition"
            parameters = merge(local.restrict_empty, { permissionKeys = "RESOLVE_ISSUES" })
          }]
          groups = [{
            operation = "ALL"
            rules = [{
              rule_key   = "system:restrict-issue-transition"
              parameters = merge(local.restrict_empty, { permissionKeys = "CLOSE_ISSUES" })
            }]
          }]
        }]
      }
      properties = { "tf-acc-test.marker" = "start" }
    }

    "21" = {
      name = "Done"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id, atlassian_jira_status.doing.id]
      to   = atlassian_jira_status.done.id
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "RESOLVE_ISSUES" }
      }]
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "10000", mode = "replace" }
      }]
    }

    "31" = {
      name        = "Reopen"
      description = "Back to the start"
      type        = "GLOBAL"
      to          = atlassian_jira_status.todo.id
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "", mode = "" }
      }]
    }
%[4]s  }
}
`, name, description, moreStatuses, moreTransitions)
}

// TestIntegrationWorkflowResource_importTransitions creates a workflow with
// transitions and rules outside Terraform, imports it by name and by ID, and
// checks that the matching configuration plans no changes.
func TestIntegrationWorkflowResource_importTransitions(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	description := fmt.Sprintf("Integration test workflow with transitions (run %s)", testutil.RunID())
	const address = "atlassian_jira_workflow.test"

	todo := transitionsTestStatus{address: "atlassian_jira_status.todo", name: rName + "-todo", category: "TODO"}
	doing := transitionsTestStatus{address: "atlassian_jira_status.doing", name: rName + "-doing", category: "IN_PROGRESS"}
	done := transitionsTestStatus{address: "atlassian_jira_status.done", name: rName + "-done", category: "DONE"}
	var workflowID string

	// Delete the workflow if a failed step left it out of state. Destroy
	// deletes it otherwise, and then this finds nothing.
	t.Cleanup(func() {
		if workflowID == "" {
			return
		}
		client, err := testutil.SweepClient()
		if err != nil {
			t.Logf("cleanup: %s", err)
			return
		}
		if _, err := client.DeleteWithStatus(context.Background(),
			"/rest/api/3/workflow/"+atlassian.PathEscape(workflowID)); err != nil {
			t.Logf("cleanup: deleting workflow %s: %s", workflowID, err)
		}
	})

	config := transitionsTestWorkflowConfig(rName, description)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckWorkflowDestroyed,
		Steps: []resource.TestStep{
			// The statuses come first, so the workflow can use their IDs.
			{
				Config: transitionsTestStatusesConfig(rName),
				Check: func(s *terraform.State) error {
					for _, st := range []*transitionsTestStatus{&todo, &doing, &done} {
						rs, ok := s.RootModule().Resources[st.address]
						if !ok {
							return fmt.Errorf("%s not in state", st.address)
						}
						st.id = rs.Primary.ID
					}
					return nil
				},
			},
			// Create the workflow outside Terraform and import it by name.
			{
				PreConfig: func() {
					id, err := createTransitionsTestWorkflow(rName, description, todo, doing, done)
					if err != nil {
						t.Fatal(err)
					}
					workflowID = id
				},
				Config:             config,
				ResourceName:       address,
				ImportState:        true,
				ImportStateId:      rName,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					for _, st := range states {
						if st.Attributes["name"] != rName {
							continue
						}
						if st.ID != workflowID {
							return fmt.Errorf("imported id %q, want %q", st.ID, workflowID)
						}
						if st.Attributes["transitions.%"] != "4" {
							return fmt.Errorf("imported %s transitions, want 4", st.Attributes["transitions.%"])
						}
						return nil
					}
					return fmt.Errorf("workflow %q not imported", rName)
				},
			},
			// The matching configuration plans no changes.
			{
				Config:   config,
				PlanOnly: true,
			},
			// An import block by ID plans the import and nothing else.
			{
				Config:          config,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return workflowID, nil
				},
			},
		},
	})
}

// createTestConfig creates five statuses, one at a time, and in the same
// apply a workflow with its transitions: an initial transition with a
// validator, directed transitions with three levels of conditions, a post
// function and a property, back-edges from review and doing, and a global
// transition to canceled. With invalid, it adds a second workflow whose
// transition goes to a status the workflow does not have.
func createTestConfig(name, description string, invalid bool) string {
	config := transitionsTestStatusesConfig(name) + fmt.Sprintf(`
resource "atlassian_jira_status" "review" {
  name            = "%[1]s-review"
  description     = ""
  status_category = "IN_PROGRESS"
  depends_on      = [atlassian_jira_status.done]
}

resource "atlassian_jira_status" "canceled" {
  name            = "%[1]s-canceled"
  description     = ""
  status_category = "DONE"
  depends_on      = [atlassian_jira_status.review]
}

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
  name        = %[1]q
  description = %[2]q
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.doing.id,
    atlassian_jira_status.review.id,
    atlassian_jira_status.done.id,
    atlassian_jira_status.canceled.id,
  ]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "CREATE_ISSUES" }
      }]
    }

    "11" = {
      name = "Start progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.doing.id
      conditions = {
        operation = "ALL"
        rules = [{
          rule_key   = "system:restrict-issue-transition"
          parameters = merge(local.restrict_empty, { permissionKeys = "TRANSITION_ISSUES" })
        }]
        groups = [{
          operation = "ANY"
          rules = [{
            rule_key   = "system:restrict-issue-transition"
            parameters = merge(local.restrict_empty, { permissionKeys = "RESOLVE_ISSUES" })
          }]
          groups = [{
            operation = "ALL"
            rules = [{
              rule_key   = "system:restrict-issue-transition"
              parameters = merge(local.restrict_empty, { permissionKeys = "CLOSE_ISSUES" })
            }]
          }]
        }]
      }
      properties = { "tf-acc-test.marker" = "start" }
    }

    "21" = {
      name = "Request review"
      type = "DIRECTED"
      from = [atlassian_jira_status.doing.id]
      to   = atlassian_jira_status.review.id
    }

    "31" = {
      name        = "Changes requested"
      description = "Back to work"
      type        = "DIRECTED"
      from        = [atlassian_jira_status.review.id]
      to          = atlassian_jira_status.doing.id
    }

    "41" = {
      name = "Approve"
      type = "DIRECTED"
      from = [atlassian_jira_status.review.id]
      to   = atlassian_jira_status.done.id
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "RESOLVE_ISSUES" }
      }]
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "10000", mode = "replace" }
      }]
    }

    "51" = {
      name = "Stop progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.doing.id, atlassian_jira_status.review.id]
      to   = atlassian_jira_status.todo.id
    }

    "61" = {
      name = "Cancel"
      type = "GLOBAL"
      to   = atlassian_jira_status.canceled.id
    }
  }
}
`, name, description)
	if !invalid {
		return config
	}
	return config + fmt.Sprintf(`
resource "atlassian_jira_workflow" "invalid" {
  name     = "%s-invalid"
  statuses = [atlassian_jira_status.todo.id]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
    }

    "11" = {
      name = "Finish"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.done.id
    }
  }
}
`, name)
}

// partialRestrictConfig adds a workflow whose condition lists only
// permissionKeys of the parameters Jira stores for it.
func partialRestrictConfig(name string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_workflow" "partial" {
  name     = "%s-partial"
  statuses = [atlassian_jira_status.todo.id, atlassian_jira_status.doing.id]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
    }

    "11" = {
      name = "Start progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.doing.id
      conditions = {
        operation = "ALL"
        rules = [{
          rule_key   = "system:restrict-issue-transition"
          parameters = { permissionKeys = "TRANSITION_ISSUES" }
        }]
      }
    }
  }
}
`, name)
}

// workflowIDByName returns the entity ID of the workflow with the given name,
// or "" when there is none.
func workflowIDByName(client *atlassian.Client, name string) (string, error) {
	var result struct {
		Workflows []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"workflows"`
	}
	status, err := client.PostWithStatus(context.Background(), "/rest/api/3/workflows",
		map[string][]string{"workflowNames": {name}}, &result)
	if err != nil {
		return "", fmt.Errorf("reading workflow %q: %w", name, err)
	}
	if status == http.StatusNotFound {
		return "", nil
	}
	for _, wf := range result.Workflows {
		if wf.Name == name {
			return wf.ID, nil
		}
	}
	return "", nil
}

// TestIntegrationWorkflowResource_createTransitions creates statuses and a
// workflow with its transitions in one apply. Jira keeps the configured
// transition IDs and gives each rule an ID, the configuration then plans no
// changes, and neither does an import of the workflow by ID. A workflow whose
// transition goes to a status it does not have fails Jira's validation, and
// nothing is created. A workflow whose condition leaves out parameters Jira
// stores is created, fails the apply and is tainted; leaving it out of the
// configuration then deletes it.
func TestIntegrationWorkflowResource_createTransitions(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	description := fmt.Sprintf("Integration test workflow created with transitions (run %s)", testutil.RunID())
	const address = "atlassian_jira_workflow.test"

	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}

	// Delete the workflows if a failed step left them out of state. Destroy
	// deletes the valid one otherwise, and then this finds nothing.
	t.Cleanup(func() {
		for _, name := range []string{rName, rName + "-invalid", rName + "-partial"} {
			id, err := workflowIDByName(client, name)
			if err != nil {
				t.Logf("cleanup: %s", err)
				continue
			}
			if id == "" {
				continue
			}
			if _, err := client.DeleteWithStatus(context.Background(),
				"/rest/api/3/workflow/"+atlassian.PathEscape(id)); err != nil {
				t.Logf("cleanup: deleting workflow %s: %s", id, err)
			}
		}
	})

	config := createTestConfig(rName, description, false)

	// createdAsConfigured checks the workflow as Jira holds it: the configured
	// transition IDs, a global transition, and an ID for every rule.
	createdAsConfigured := func(s *terraform.State) error {
		id := s.RootModule().Resources[address].Primary.ID
		raw, err := readRawWorkflow(id)
		if err != nil {
			return err
		}
		var ids []string
		for _, tr := range raw["transitions"].([]interface{}) {
			ids = append(ids, tr.(map[string]interface{})["id"].(string))
		}
		slices.Sort(ids)
		if want := []string{"1", "11", "21", "31", "41", "51", "61"}; !slices.Equal(ids, want) {
			return fmt.Errorf("transition IDs %v, want %v", ids, want)
		}
		if got := raw.transition("61")["type"]; got != "GLOBAL" {
			return fmt.Errorf("transition 61 type %v, want GLOBAL", got)
		}
		for _, tid := range []string{"1", "11", "41"} {
			rules := ruleIDs(raw.transition(tid))
			if len(rules) == 0 || slices.Contains(rules, "") {
				return fmt.Errorf("transition %s rule IDs %v, want an ID for every rule", tid, rules)
			}
		}
		t.Logf("created workflow %s version %v, status layouts %v", id, raw.versionNumber(), raw.statusLayouts())
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckWorkflowDestroyed,
		Steps: []resource.TestStep{
			// The statuses and the workflow with its transitions, in one apply.
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(address, "id"),
					resource.TestCheckResourceAttrSet(address, "version.number"),
					resource.TestCheckResourceAttr(address, "statuses.#", "5"),
					resource.TestCheckResourceAttr(address, "transitions.%", "7"),
					resource.TestCheckResourceAttrPair(address, "transitions.61.to", "atlassian_jira_status.canceled", "id"),
					resource.TestCheckResourceAttrPair(address, "transitions.31.to", "atlassian_jira_status.doing", "id"),
					resource.TestCheckResourceAttr(address, "transitions.51.from.#", "2"),
					resource.TestCheckResourceAttr(address,
						"transitions.11.conditions.groups.0.groups.0.rules.0.parameters.permissionKeys", "CLOSE_ISSUES"),
					createdAsConfigured,
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			// An import block by ID plans the import and nothing else.
			{
				Config:          config,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
			// A transition to a status the workflow does not have fails Jira's validation.
			{
				Config:      createTestConfig(rName, description, true),
				ExpectError: regexp.MustCompile(`Jira rejected the creation of workflow`),
			},
			{
				PreConfig: func() {
					id, err := workflowIDByName(client, rName+"-invalid")
					if err != nil {
						t.Fatal(err)
					}
					if id != "" {
						t.Fatalf("workflow %s-invalid was created as %s", rName, id)
					}
				},
				Config:   config,
				PlanOnly: true,
			},
			// Jira stores the parameters the condition leaves out, so the apply fails.
			{
				Config: config + partialRestrictConfig(rName),
				ExpectError: regexp.MustCompile(`(?s)Jira stores the transitions of workflow.*` +
					`transition 11: conditions.*The workflow is tainted`),
			},
			// The tainted workflow is deleted when the configuration drops it.
			{
				Config: config,
				Check: func(*terraform.State) error {
					id, err := workflowIDByName(client, rName+"-partial")
					if err != nil {
						return err
					}
					if id != "" {
						return fmt.Errorf("workflow %s-partial still exists as %s", rName, id)
					}
					return nil
				},
			},
		},
	})
}
