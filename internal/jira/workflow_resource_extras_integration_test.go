package jira_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// extrasTestConfig creates three statuses and a workflow with the given
// top-level attributes, transition 11 with the given event, or none when it
// is empty, and the data source that reads the workflow by name.
func extrasTestConfig(name, description, attributes, event string) string {
	eventLine := ""
	if event != "" {
		eventLine = fmt.Sprintf("      custom_issue_event_id = %q\n", event)
	}
	return transitionsTestStatusesConfig(name) + fmt.Sprintf(`
resource "atlassian_jira_workflow" "test" {
  name        = %[1]q
  description = %[2]q
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.doing.id,
    atlassian_jira_status.done.id,
  ]
%[3]s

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
%[4]s    }

    "21" = {
      name = "Finish"
      type = "DIRECTED"
      from = [atlassian_jira_status.doing.id]
      to   = atlassian_jira_status.done.id
    }
  }
}

data "atlassian_jira_workflow" "test" {
  name = atlassian_jira_workflow.test.name
}
`, name, description, attributes, eventLine)
}

// systemEventIDs returns the IDs of Jira's Issue Resolved and Issue Updated
// events. A transition cannot name the Generic Event, which is the default.
func systemEventIDs(t *testing.T, client *atlassian.Client) (resolved, updated string) {
	t.Helper()
	var events []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/events", &events); err != nil {
		t.Fatalf("listing events: %s", err)
	}
	for _, e := range events {
		switch e.Name {
		case "Issue Resolved":
			resolved = fmt.Sprint(e.ID)
		case "Issue Updated":
			updated = fmt.Sprint(e.ID)
		}
	}
	if resolved == "" || updated == "" {
		t.Fatalf("events %v lack Issue Resolved or Issue Updated", events)
	}
	return resolved, updated
}

// checkRawExtras checks what Jira holds for the workflow: the properties of
// the status of statusAddress, and the event of each transition. It logs the
// raw values, so a run records how Jira stores them.
func checkRawExtras(t *testing.T, statusAddress string, wantProperties map[string]interface{}, wantEvents map[string]string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		raw, err := readRawWorkflow(s.RootModule().Resources["atlassian_jira_workflow.test"].Primary.ID)
		if err != nil {
			return err
		}
		statusID := s.RootModule().Resources[statusAddress].Primary.ID
		for _, st := range raw["statuses"].([]interface{}) {
			sm := st.(map[string]interface{})
			if sm["statusReference"] != statusID {
				continue
			}
			t.Logf("status %s properties as Jira holds them: %v", statusID, sm["properties"])
			if !reflect.DeepEqual(sm["properties"], wantProperties) {
				return fmt.Errorf("status %s properties = %v, want %v", statusID, sm["properties"], wantProperties)
			}
		}
		for _, id := range []string{"1", "11", "21"} {
			tr := raw.transition(id)
			if tr == nil {
				return fmt.Errorf("the workflow has no transition %s", id)
			}
			t.Logf("transition %s customIssueEventId as Jira holds it: %#v", id, tr["customIssueEventId"])
			got, _ := tr["customIssueEventId"].(string)
			if got != wantEvents[id] {
				return fmt.Errorf("transition %s event = %q, want %q", id, got, wantEvents[id])
			}
		}
		return nil
	}
}

// checkChangeSummary checks that the workflow's history has an entry with
// the change summary.
func checkChangeSummary(client *atlassian.Client, summary string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id := s.RootModule().Resources["atlassian_jira_workflow.test"].Primary.ID
		var history struct {
			Entries []struct {
				WorkflowVersion int64 `json:"workflowVersion"`
				ChangeSummary   *struct {
					Summary string `json:"summary"`
				} `json:"changeSummary"`
			} `json:"entries"`
		}
		if err := client.Post(context.Background(), "/rest/api/3/workflow/history/list",
			map[string]string{"workflowId": id}, &history); err != nil {
			return fmt.Errorf("reading the history of workflow %s: %w", id, err)
		}
		for _, e := range history.Entries {
			if e.ChangeSummary != nil && e.ChangeSummary.Summary == summary {
				return nil
			}
		}
		return fmt.Errorf("the history of workflow %s has no entry with change summary %q: %+v", id, summary, history.Entries)
	}
}

// TestIntegrationWorkflowResource_statusPropertiesAndEvents creates a
// workflow with a status property and an event on one transition. The
// configuration then plans no changes, and neither does an import. An update
// with a change summary moves the property to another status and changes the
// event, and Jira's history records the summary. Leaving status_properties
// out keeps what Jira holds; leaving the event out removes it. The data
// source reads the same properties and transitions.
func TestIntegrationWorkflowResource_statusPropertiesAndEvents(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	description := fmt.Sprintf("Integration test workflow with status properties and events (run %s)", testutil.RunID())
	const address = "atlassian_jira_workflow.test"
	const data = "data.atlassian_jira_workflow.test"
	const summary = "Lock issues in Done instead of In Progress"

	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	// Delete the workflow if a failed step left it out of state.
	t.Cleanup(func() {
		id, err := workflowIDByName(client, rName)
		if err != nil {
			t.Logf("cleanup: %s", err)
			return
		}
		if id == "" {
			return
		}
		if _, err := client.DeleteWithStatus(context.Background(),
			"/rest/api/3/workflow/"+atlassian.PathEscape(id)); err != nil {
			t.Logf("cleanup: deleting workflow %s: %s", id, err)
		}
	})
	resolved, updatedEvent := systemEventIDs(t, client)

	created := extrasTestConfig(rName, description,
		`  status_properties = { (atlassian_jira_status.doing.id) = { "jira.issue.editable" = "false" } }`, resolved)
	updated := extrasTestConfig(rName, description,
		`  status_properties = { (atlassian_jira_status.done.id) = { "jira.issue.editable" = "false" } }
  change_summary    = "`+summary+`"`, updatedEvent)
	leftOut := extrasTestConfig(rName, description, `  change_summary = "`+summary+`"`, "")
	update := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
	}
	locked := map[string]interface{}{"jira.issue.editable": "false"}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckWorkflowDestroyed,
		Steps: []resource.TestStep{
			{
				Config: created,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(address, "transitions.11.custom_issue_event_id", resolved),
					resource.TestCheckNoResourceAttr(address, "transitions.1.custom_issue_event_id"),
					resource.TestCheckNoResourceAttr(address, "transitions.21.custom_issue_event_id"),
					checkRawExtras(t, "atlassian_jira_status.doing", locked, map[string]string{"11": resolved}),
					resource.TestCheckResourceAttrPair(data, "id", address, "id"),
					resource.TestCheckResourceAttr(data, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(data, "transitions.%", "3"),
					resource.TestCheckResourceAttr(data, "transitions.11.custom_issue_event_id", resolved),
				),
			},
			{
				Config:   created,
				PlanOnly: true,
			},
			{
				Config:          created,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
			{
				Config:           updated,
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(address, "transitions.11.custom_issue_event_id", updatedEvent),
					checkRawExtras(t, "atlassian_jira_status.done", locked, map[string]string{"11": updatedEvent}),
					checkRawExtras(t, "atlassian_jira_status.doing", map[string]interface{}{}, map[string]string{"11": updatedEvent}),
					checkChangeSummary(client, summary),
				),
			},
			{
				Config:   updated,
				PlanOnly: true,
			},
			{
				Config:           leftOut,
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "status_properties.%", "1"),
					resource.TestCheckNoResourceAttr(address, "transitions.11.custom_issue_event_id"),
					checkRawExtras(t, "atlassian_jira_status.done", locked, map[string]string{}),
				),
			},
			{
				Config:   leftOut,
				PlanOnly: true,
			},
		},
	})
}
