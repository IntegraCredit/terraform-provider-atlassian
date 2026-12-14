package jira_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// screenTransitions are the merged workflow's added transitions, with
// screenID as the screen of transition 41 when it is not empty.
func screenTransitions(screenID string) string {
	screen := ""
	if screenID != "" {
		screen = fmt.Sprintf("      screen_id = %q\n", screenID)
	}
	return fmt.Sprintf(`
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
    }
`, screen)
}

// transitionScreen returns the transitionScreen Jira holds for a transition
// of the created workflow, or nil when it has none.
func (s *workflowCreateServer) transitionScreen(id string) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var doc struct {
		Workflows []struct {
			Transitions []struct {
				ID               string                 `json:"id"`
				TransitionScreen map[string]interface{} `json:"transitionScreen"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(s.doc, &doc); err != nil {
		return nil, err
	}
	for _, t := range doc.Workflows[0].Transitions {
		if t.ID == id {
			return t.TransitionScreen, nil
		}
	}
	return nil, fmt.Errorf("the workflow has no transition %s", id)
}

// checkTransitionScreen checks that Jira holds screenID as the screen of the
// transition, with the rule key Jira uses for one, or no screen when screenID
// is empty.
func checkTransitionScreen(server *workflowCreateServer, transition, screenID string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := server.transitionScreen(transition)
		if err != nil {
			return err
		}
		if screenID == "" {
			if got != nil {
				return fmt.Errorf("transition %s has screen %v, want none", transition, got)
			}
			return nil
		}
		if got == nil {
			return fmt.Errorf("transition %s has no screen, want %s", transition, screenID)
		}
		delete(got, "id")
		want := map[string]interface{}{
			"ruleKey":    "system:transition-screen",
			"parameters": map[string]interface{}{"screenId": screenID},
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("transition %s screen %v, want %v", transition, got, want)
		}
		return nil
	}
}

// TestAccWorkflowResource_transitionScreens creates a workflow with a screen
// on one transition, imports it, changes the screen and then removes it. A
// screen ID that is not a number fails the plan. The workflow is gone from
// Jira after the destroy.
func TestAccWorkflowResource_transitionScreens(t *testing.T) {
	server := newWorkflowCreateServer(t, nil)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const address = "atlassian_jira_workflow.test"
	const name = "tf-test-workflow-screens"
	config := func(screenID string) string {
		return transitionsFixtureConfigWith(name, "Done", mergedStatuses, screenTransitions(screenID))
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
			{
				Config:      config("Merge screen"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`must be a screen ID`),
			},
			{
				Config: config("10050"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "transitions.41.screen_id", "10050"),
					resource.TestCheckNoResourceAttr(address, "transitions.51.screen_id"),
					checkTransitionScreen(server, "41", "10050"),
					checkTransitionScreen(server, "51", ""),
				),
			},
			{
				Config:   config("10050"),
				PlanOnly: true,
			},
			{
				Config:          config("10050"),
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   createdTransitionsID,
			},
			{
				Config: config("10060"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "transitions.41.screen_id", "10060"),
					checkTransitionScreen(server, "41", "10060"),
				),
			},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(address, "transitions.41.screen_id"),
					checkTransitionScreen(server, "41", ""),
				),
			},
			{
				Config:   config(""),
				PlanOnly: true,
			},
		},
	})
}
