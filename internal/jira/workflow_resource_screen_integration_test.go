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

// transitionScreensTestConfig creates three statuses, one at a time, two
// screens, and a workflow whose transitions 11 and 21 show the screens named
// by start and finish, "first" or "second", or no screen when empty.
func transitionScreensTestConfig(name, description, start, finish string) string {
	screen := func(which string) string {
		if which == "" {
			return ""
		}
		return fmt.Sprintf("      screen_id = atlassian_jira_screen.%s.id\n", which)
	}
	return transitionsTestStatusesConfig(name) + fmt.Sprintf(`
resource "atlassian_jira_screen" "first" {
  name        = "%[1]s-first"
  description = %[2]q
}

resource "atlassian_jira_screen" "second" {
  name        = "%[1]s-second"
  description = %[2]q
}

resource "atlassian_jira_workflow" "test" {
  name        = %[1]q
  description = %[2]q
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.doing.id,
    atlassian_jira_status.done.id,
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
%[3]s    }

    "21" = {
      name = "Finish"
      type = "DIRECTED"
      from = [atlassian_jira_status.doing.id]
      to   = atlassian_jira_status.done.id
%[4]s    }
  }
}
`, name, description, screen(start), screen(finish))
}

// checkRawTransitionScreen checks the screen Jira holds for a transition of
// the workflow: the screen of screenAddress, or none when it is empty. It
// logs what Jira holds, so a run records the rule as Jira stores it.
func checkRawTransitionScreen(t *testing.T, transition, screenAddress string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		raw, err := readRawWorkflow(s.RootModule().Resources["atlassian_jira_workflow.test"].Primary.ID)
		if err != nil {
			return err
		}
		tr := raw.transition(transition)
		if tr == nil {
			return fmt.Errorf("the workflow has no transition %s", transition)
		}
		got, _ := tr["transitionScreen"].(map[string]interface{})
		t.Logf("transition %s transitionScreen as Jira holds it: %v", transition, tr["transitionScreen"])
		if screenAddress == "" {
			if got != nil {
				return fmt.Errorf("transition %s has screen %v, want none", transition, got)
			}
			return nil
		}
		screenID := s.RootModule().Resources[screenAddress].Primary.ID
		if got == nil {
			return fmt.Errorf("transition %s has no screen, want %s", transition, screenID)
		}
		if id, _ := got["id"].(string); id == "" {
			return fmt.Errorf("transition %s screen rule has no ID: %v", transition, got)
		}
		want := map[string]interface{}{"screenId": screenID}
		if got["ruleKey"] != "system:transition-screen" || !reflect.DeepEqual(got["parameters"], want) {
			return fmt.Errorf("transition %s screen %v, want rule system:transition-screen with parameters %v",
				transition, got, want)
		}
		return nil
	}
}

// TestIntegrationWorkflowResource_transitionScreens creates two screens and a
// workflow whose transition shows one of them, in one apply. The
// configuration then plans no changes, and neither does an import of the
// workflow by ID. Changing the screen and adding one to another transition is
// an in-place update, and so is removing both.
func TestIntegrationWorkflowResource_transitionScreens(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	description := fmt.Sprintf("Integration test workflow with transition screens (run %s)", testutil.RunID())
	const address = "atlassian_jira_workflow.test"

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

	withFirst := transitionScreensTestConfig(rName, description, "first", "")
	changed := transitionScreensTestConfig(rName, description, "second", "first")
	without := transitionScreensTestConfig(rName, description, "", "")
	update := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckWorkflowDestroyed,
		Steps: []resource.TestStep{
			{
				Config: withFirst,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(address, "transitions.11.screen_id", "atlassian_jira_screen.first", "id"),
					resource.TestCheckNoResourceAttr(address, "transitions.21.screen_id"),
					checkRawTransitionScreen(t, "11", "atlassian_jira_screen.first"),
					checkRawTransitionScreen(t, "21", ""),
				),
			},
			{
				Config:   withFirst,
				PlanOnly: true,
			},
			{
				Config:          withFirst,
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
			{
				Config:           changed,
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(address, "transitions.11.screen_id", "atlassian_jira_screen.second", "id"),
					resource.TestCheckResourceAttrPair(address, "transitions.21.screen_id", "atlassian_jira_screen.first", "id"),
					checkRawTransitionScreen(t, "11", "atlassian_jira_screen.second"),
					checkRawTransitionScreen(t, "21", "atlassian_jira_screen.first"),
				),
			},
			{
				Config:   changed,
				PlanOnly: true,
			},
			{
				Config:           without,
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(address, "transitions.11.screen_id"),
					resource.TestCheckNoResourceAttr(address, "transitions.21.screen_id"),
					checkRawTransitionScreen(t, "11", ""),
					checkRawTransitionScreen(t, "21", ""),
				),
			},
			{
				Config:   without,
				PlanOnly: true,
			},
		},
	})
}
