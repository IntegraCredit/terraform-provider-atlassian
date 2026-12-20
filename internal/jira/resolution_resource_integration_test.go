package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	resource.AddTestSweepers("atlassian_jira_resolution", &resource.Sweeper{
		Name: "atlassian_jira_resolution",
		F:    sweepResolutions,
	})
}

// sweepResolutions deletes the test resolutions. Jira needs a replacement
// for each: a resolution the tests did not create, Jira's default if it has
// one.
func sweepResolutions(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()

	values, err := client.GetAllPages(ctx, "/rest/api/3/resolution/search")
	if err != nil {
		return fmt.Errorf("listing resolutions for sweep: %w", err)
	}
	type sweptResolution struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Default bool   `json:"default"`
	}
	var swept []sweptResolution
	replacement := ""
	for _, raw := range values {
		var resolution sweptResolution
		if err := json.Unmarshal(raw, &resolution); err != nil {
			continue
		}
		switch {
		case strings.HasPrefix(resolution.Name, "tf-acc-test-"):
			swept = append(swept, resolution)
		case replacement == "" || resolution.Default:
			replacement = resolution.ID
		}
	}
	if len(swept) > 0 && replacement == "" {
		return fmt.Errorf("no resolution to give the issues of the test resolutions")
	}
	for _, resolution := range swept {
		apiPath := "/rest/api/3/resolution/" + atlassian.PathEscape(resolution.ID) + "?replaceWith=" + atlassian.QueryEscape(replacement)
		if err := deleteJiraTask(ctx, client, apiPath); err != nil {
			fmt.Printf("[WARN] Failed to delete resolution %q (%s): %s\n", resolution.Name, resolution.ID, err)
		}
	}
	return nil
}

// siteResolutionID returns a resolution the tests did not create, Jira's
// default if it has one. The test resolutions name it as their replacement:
// a site need not have a default resolution, and Jira's delete needs one.
func siteResolutionID(t *testing.T) string {
	t.Helper()
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	values, err := client.GetAllPages(context.Background(), "/rest/api/3/resolution/search")
	if err != nil {
		t.Fatalf("listing resolutions: %s", err)
	}
	found := ""
	for _, raw := range values {
		var resolution struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Default bool   `json:"default"`
		}
		if err := json.Unmarshal(raw, &resolution); err != nil {
			t.Fatalf("reading a resolution: %s", err)
		}
		if strings.HasPrefix(resolution.Name, "tf-acc-test-") {
			continue
		}
		if resolution.Default {
			return resolution.ID
		}
		if found == "" {
			found = resolution.ID
		}
	}
	if found == "" {
		t.Fatal("the site has no resolution the tests did not create")
	}
	return found
}

// TestIntegrationResolutionResource_basic creates, imports, updates and
// deletes a resolution, with one of the site's resolutions as its
// replacement.
func TestIntegrationResolutionResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	replacementID := siteResolutionID(t)
	config := func(name, description string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_resolution" "test" {
  name            = %[1]q
  description     = %[2]q
  replace_with_id = %[3]q
}

data "atlassian_jira_resolution" "test" {
  name = atlassian_jira_resolution.test.name
}
`, name, description, replacementID)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckResolutionDestroyed,
		Steps: []resource.TestStep{
			{
				Config: config(rName, "Integration test resolution"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(resolutionAddress, "id"),
					resource.TestCheckResourceAttr(resolutionAddress, "name", rName),
					resource.TestCheckResourceAttr(resolutionAddress, "description", "Integration test resolution"),
					resource.TestCheckResourceAttr(resolutionAddress, "replace_with_id", replacementID),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_resolution.test", "id", resolutionAddress, "id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.test", "description", "Integration test resolution"),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.test", "is_default", "false"),
				),
			},
			{
				ResourceName:            resolutionAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"replace_with_id"},
			},
			{
				Config: config(rName+"-upd", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resolutionAddress, "name", rName+"-upd"),
					resource.TestCheckResourceAttr(resolutionAddress, "description", ""),
					resource.TestCheckResourceAttr("data.atlassian_jira_resolution.test", "name", rName+"-upd"),
				),
			},
		},
	})
}

func TestIntegrationResolutionResource_disappears(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	replacementID := siteResolutionID(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckResolutionDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_resolution" "test" {
  name            = %q
  replace_with_id = %q
}
`, rName, replacementID),
				Check: func(s *terraform.State) error {
					client, err := testutil.SweepClient()
					if err != nil {
						return err
					}
					apiPath := "/rest/api/3/resolution/" + atlassian.PathEscape(s.RootModule().Resources[resolutionAddress].Primary.ID) +
						"?replaceWith=" + atlassian.QueryEscape(replacementID)
					return deleteJiraTask(context.Background(), client, apiPath)
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestIntegrationWorkflowResource_resolutionRule gives a workflow
// transition's update-field rule the ID of a resolution from the
// resolution data source, instead of a fixed ID.
func TestIntegrationWorkflowResource_resolutionRule(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	const address = "atlassian_jira_workflow.test"
	replacementID := siteResolutionID(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if err := testCheckWorkflowDestroyed(s); err != nil {
				return err
			}
			return testCheckResolutionDestroyed(s)
		},
		Steps: []resource.TestStep{
			{
				Config: transitionsTestStatusesConfig(rName) + fmt.Sprintf(`
resource "atlassian_jira_resolution" "done" {
  name            = "%[1]s-done"
  replace_with_id = %[3]q
}

data "atlassian_jira_resolution" "done" {
  name = atlassian_jira_resolution.done.name
}

resource "atlassian_jira_workflow" "test" {
  name        = %[1]q
  description = "Integration test workflow (run %[2]s)"
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.done.id,
  ]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
    }

    "11" = {
      name = "Done"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.done.id
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = data.atlassian_jira_resolution.done.id, mode = "replace" }
      }]
    }
  }
}
`, rName, testutil.RunID(), replacementID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(address, "transitions.11.actions.0.parameters.value",
						"atlassian_jira_resolution.done", "id"),
				),
			},
		},
	})
}

func testCheckResolutionDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_resolution" {
			continue
		}
		var result interface{}
		statusCode, err := client.GetWithStatus(context.Background(), "/rest/api/3/resolution/"+atlassian.PathEscape(rs.Primary.ID), &result)
		if err != nil {
			return fmt.Errorf("error checking resolution %s destruction: %w", rs.Primary.ID, err)
		}
		if statusCode != http.StatusNotFound {
			return fmt.Errorf("resolution %s still exists (status %d)", rs.Primary.ID, statusCode)
		}
	}
	return nil
}
