package jira_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// extrasConfig is the merged fixture configuration with top-level attributes
// added before transitions, and transitions 41 and 51 with the given extra
// lines.
func extrasConfig(name, attributes, transition41, transition51 string) string {
	transitions := fmt.Sprintf(`
    "41" = {
      name = "Merge"
      type = "DIRECTED"
      from = ["10100"]
      to   = "10200"
%s    }

    "51" = {
      name = "Ship"
      type = "DIRECTED"
      from = ["10200"]
      to   = "10002"
%s    }
`, transition41, transition51)
	config := transitionsFixtureConfigWith(name, "Done", mergedStatuses, transitions)
	return strings.Replace(config, "\n  transitions = {", "\n"+attributes+"\n  transitions = {", 1)
}

// heldWorkflow is what the server holds for the created workflow: the
// properties of each status by reference, and the event and screen rule of
// each transition by ID.
type heldWorkflow struct {
	properties map[string]map[string]string
	events     map[string]string
	screens    map[string]map[string]interface{}
}

func (s *workflowCreateServer) held() (heldWorkflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var doc struct {
		Workflows []struct {
			Statuses []struct {
				StatusReference string            `json:"statusReference"`
				Properties      map[string]string `json:"properties"`
			} `json:"statuses"`
			Transitions []struct {
				ID                 string                 `json:"id"`
				CustomIssueEventID *string                `json:"customIssueEventId"`
				TransitionScreen   map[string]interface{} `json:"transitionScreen"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(s.doc, &doc); err != nil {
		return heldWorkflow{}, err
	}
	held := heldWorkflow{properties: map[string]map[string]string{}, events: map[string]string{}, screens: map[string]map[string]interface{}{}}
	for _, st := range doc.Workflows[0].Statuses {
		if len(st.Properties) > 0 {
			held.properties[st.StatusReference] = st.Properties
		}
	}
	for _, tr := range doc.Workflows[0].Transitions {
		if tr.CustomIssueEventID != nil {
			held.events[tr.ID] = *tr.CustomIssueEventID
		}
		if tr.TransitionScreen != nil {
			screen := tr.TransitionScreen
			delete(screen, "id")
			held.screens[tr.ID] = screen
		}
	}
	return held, nil
}

// checkHeld checks the status properties, events and screen rules the server
// holds against want.
func checkHeld(server *workflowCreateServer, want heldWorkflow) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := server.held()
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got.properties, want.properties) {
			return fmt.Errorf("status properties = %v, want %v", got.properties, want.properties)
		}
		if !reflect.DeepEqual(got.events, want.events) {
			return fmt.Errorf("events = %v, want %v", got.events, want.events)
		}
		if !reflect.DeepEqual(got.screens, want.screens) {
			return fmt.Errorf("screens = %v, want %v", got.screens, want.screens)
		}
		return nil
	}
}

// TestAccWorkflowResource_statusPropertiesEventsAndScreenRules creates a
// workflow with status properties, an event on one transition and an app's
// screen rule on another, imports it, changes all three with a change
// summary, and leaves status_properties out, which keeps what Jira holds.
// Each value the schema refuses fails the plan.
func TestAccWorkflowResource_statusPropertiesEventsAndScreenRules(t *testing.T) {
	server := newWorkflowCreateServer(t, nil)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	const name = "tf-test-workflow-extras"
	appScreen := `      screen_rule = {
        rule_key   = "app:custom-screen"
        parameters = { screenId = "10050" }
      }
`
	created := extrasConfig(name,
		`  status_properties = { "10200" = { "jira.issue.editable" = "false" } }`,
		`      custom_issue_event_id = "10001"`+"\n", appScreen)
	updatedAttributes := `  status_properties = { "3" = { "jira.issue.editable" = "false", "approval" = "required" } }
  change_summary    = "Move approval to In Progress"`
	updated := extrasConfig(name, updatedAttributes, `      custom_issue_event_id = "10002"`+"\n", "")
	propertiesLeftOut := extrasConfig(name, `  change_summary = "Move approval to In Progress"`,
		`      custom_issue_event_id = "10002"`+"\n", "")

	invalid := func(attributes, transition41, transition51, message string) resource.TestStep {
		return resource.TestStep{
			Config:      extrasConfig(name, attributes, transition41, transition51),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(message),
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			server.mu.Lock()
			defer server.mu.Unlock()
			if server.doc != nil {
				return fmt.Errorf("workflow %s still exists after destroy", createdTransitionsID)
			}
			return nil
		},
		Steps: []resource.TestStep{
			invalid(`  status_properties = { "Merged" = { "a" = "b" } }`, "", "", `must be a status ID`),
			invalid(`  status_properties = { "10200" = {} }`, "", "", `at least 1`),
			invalid(`  status_properties = { "10300" = { "a" = "b" } }`, "", "", `Invalid status properties`),
			invalid("", `      custom_issue_event_id = "Issue Resolved"`+"\n", "", `must be an event ID`),
			invalid("", `      custom_issue_event_id = "13"`+"\n", "", `Generic Event is the default event`),
			invalid("", `      screen_rule = { rule_key = "system:transition-screen" }`+"\n", "", `none of`),
			invalid("", `      screen_id   = "10050"`+"\n"+appScreen, "", `cannot be specified when`),
			invalid(`  change_summary = "first line\nsecond line"`, "", "", `must not contain control characters`),
			{
				Config: created,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(address, "status_properties.10200.jira.issue.editable", "false"),
					resource.TestCheckResourceAttr(address, "transitions.41.custom_issue_event_id", "10001"),
					resource.TestCheckNoResourceAttr(address, "transitions.51.custom_issue_event_id"),
					resource.TestCheckResourceAttr(address, "transitions.51.screen_rule.rule_key", "app:custom-screen"),
					resource.TestCheckResourceAttr(address, "transitions.51.screen_rule.parameters.screenId", "10050"),
					resource.TestCheckNoResourceAttr(address, "transitions.51.screen_id"),
					checkHeld(server, heldWorkflow{
						properties: map[string]map[string]string{"10200": {"jira.issue.editable": "false"}},
						events:     map[string]string{"41": "10001"},
						screens: map[string]map[string]interface{}{"51": {
							"ruleKey": "app:custom-screen", "parameters": map[string]interface{}{"screenId": "10050"},
						}},
					}),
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
				ImportStateId:   createdTransitionsID,
			},
			{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(address, "status_properties.3.approval", "required"),
					resource.TestCheckResourceAttr(address, "transitions.41.custom_issue_event_id", "10002"),
					resource.TestCheckNoResourceAttr(address, "transitions.51.screen_rule"),
					resource.TestCheckResourceAttr(address, "change_summary", "Move approval to In Progress"),
					checkHeld(server, heldWorkflow{
						properties: map[string]map[string]string{"3": {"jira.issue.editable": "false", "approval": "required"}},
						events:     map[string]string{"41": "10002"},
						screens:    map[string]map[string]interface{}{},
					}),
				),
			},
			{
				Config:   updated,
				PlanOnly: true,
			},
			{
				Config:   propertiesLeftOut,
				PlanOnly: true,
			},
		},
	})
}
