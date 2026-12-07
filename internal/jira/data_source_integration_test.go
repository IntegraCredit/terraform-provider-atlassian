package jira_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func TestIntegrationPermissionSchemeDataSource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPermissionSchemeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_permission_scheme" "test" {
  name        = %q
  description = "DS integration test (run %s)"
}

data "atlassian_jira_permission_scheme" "test" {
  name = atlassian_jira_permission_scheme.test.name
}
`, rName, testutil.RunID()),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(
						"data.atlassian_jira_permission_scheme.test", "id",
						"atlassian_jira_permission_scheme.test", "id",
					),
					resource.TestCheckResourceAttr("data.atlassian_jira_permission_scheme.test", "name", rName),
				),
			},
		},
	})
}

func TestIntegrationScreenDataSource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckScreenDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_screen" "test" {
  name        = %q
  description = "DS integration test (run %s)"
}

data "atlassian_jira_screen" "test" {
  name = atlassian_jira_screen.test.name
}
`, rName, testutil.RunID()),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(
						"data.atlassian_jira_screen.test", "id",
						"atlassian_jira_screen.test", "id",
					),
					resource.TestCheckResourceAttr("data.atlassian_jira_screen.test", "name", rName),
				),
			},
		},
	})
}

// TestIntegrationScreenDataSource_tabs puts fields on the tab Jira creates with a
// screen, found through the data source. It checks that Jira has only that tab, that
// renaming the screen updates the fields resource rather than replacing it, and that
// pointing it at another tab moves the fields in one apply.
func TestIntegrationScreenDataSource_tabs(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	const (
		ds     = "data.atlassian_jira_screen.test"
		fields = "atlassian_jira_screen_tab_fields.test"
		second = "atlassian_jira_screen_tab.second"
	)
	var screenID, tabID, firstTabID string

	// tabRef is the tab_id expression. extra is appended to the configuration.
	config := func(name, tabRef, extra string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_screen" "test" {
  name        = %q
  description = "DS integration test (run %s)"
}

data "atlassian_jira_screen" "test" {
  name = atlassian_jira_screen.test.name
}

resource "atlassian_jira_screen_tab_fields" "test" {
  screen_id = atlassian_jira_screen.test.id
  tab_id    = %s
  fields    = ["summary", "description"]
}
%s`, name, testutil.RunID(), tabRef, extra)
	}
	const firstTab = "data.atlassian_jira_screen.test.tabs[0].id"
	const secondTab = `
resource "atlassian_jira_screen_tab" "second" {
  screen_id = atlassian_jira_screen.test.id
  name      = "Second"
}
`
	captureIDs := func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[fields]
		if !ok {
			return fmt.Errorf("%s not found in state", fields)
		}
		screenID = rs.Primary.Attributes["screen_id"]
		tabID = rs.Primary.Attributes["tab_id"]
		if firstTabID == "" {
			firstTabID = tabID
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckScreenDestroyed,
		Steps: []resource.TestStep{
			{
				Config: config(rName, firstTab, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "tabs.#", "1"),
					resource.TestCheckResourceAttrPair(fields, "tab_id", ds, "tabs.0.id"),
					captureIDs,
					testCheckJiraScreenOnlyTab(&screenID, &tabID),
					testCheckJiraTabFields(&screenID, &tabID, "summary", "description"),
				),
			},
			{
				// The rename makes the data source wait for the apply, so tab_id is
				// unknown at plan time.
				Config: config(rName+"-renamed", firstTab, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fields, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "name", rName+"-renamed"),
					resource.TestCheckResourceAttrPair(fields, "tab_id", ds, "tabs.0.id"),
					testCheckJiraScreenOnlyTab(&screenID, &tabID),
					testCheckJiraTabFields(&screenID, &tabID, "summary", "description"),
				),
			},
			{
				// Another tab of the same screen. Jira allows a field on only one tab of
				// a screen, so the update must empty the old tab before it fills the new one.
				Config: config(rName+"-renamed", second+".id", secondTab),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fields, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(fields, "tab_id", second, "id"),
					captureIDs,
					testCheckJiraTabFields(&screenID, &firstTabID),
					testCheckJiraTabFields(&screenID, &tabID, "summary", "description"),
				),
			},
		},
	})
}

// testCheckJiraScreenOnlyTab reads the screen's tabs from Jira and checks that
// the given tab is the only one.
func testCheckJiraScreenOnlyTab(screenID, tabID *string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		client, err := testutil.SweepClient()
		if err != nil {
			return fmt.Errorf("creating client: %w", err)
		}
		var tabs []struct {
			ID int64 `json:"id"`
		}
		apiPath := fmt.Sprintf("/rest/api/3/screens/%s/tabs", *screenID)
		if err := client.Get(context.Background(), apiPath, &tabs); err != nil {
			return fmt.Errorf("reading screen tabs: %w", err)
		}
		if len(tabs) != 1 || fmt.Sprintf("%d", tabs[0].ID) != *tabID {
			return fmt.Errorf("Jira lists the screen's tabs as %v, want only %s", tabs, *tabID)
		}
		return nil
	}
}
