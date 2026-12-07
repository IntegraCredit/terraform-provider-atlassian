package jira_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func testAccScreenTabFieldsConfig(fields ...string) string {
	quoted := make([]string, len(fields))
	for i, f := range fields {
		quoted[i] = fmt.Sprintf("%q", f)
	}
	return fmt.Sprintf(`
resource "atlassian_jira_screen_tab_fields" "t" {
  screen_id = "10100"
  tab_id    = "10200"
  fields    = [%s]
}
`, strings.Join(quoted, ", "))
}

// TestAccScreenTabFieldsResource_basic takes over a tab, reorders it in place,
// imports it, detects an out-of-band reorder, and empties the tab on destroy.
func TestAccScreenTabFieldsResource_basic(t *testing.T) {
	fake := jira.NewFakeScreenTabs(t)
	fake.SetFields("10100", "10200", "summary", "assignee")

	t.Setenv("ATLASSIAN_URL", fake.URL())
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const addr = "atlassian_jira_screen_tab_fields.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if got := fake.Fields("10100", "10200"); len(got) != 0 {
				return fmt.Errorf("tab still holds %q after destroy", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccScreenTabFieldsConfig("summary", "description", "labels"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "10100/10200"),
					resource.TestCheckResourceAttr(addr, "fields.#", "3"),
					resource.TestCheckResourceAttr(addr, "fields.0", "summary"),
					resource.TestCheckResourceAttr(addr, "fields.1", "description"),
					resource.TestCheckResourceAttr(addr, "fields.2", "labels"),
					testAccCheckFakeTab(fake, "summary", "description", "labels"),
				),
			},
			{
				Config: testAccScreenTabFieldsConfig("labels", "summary", "description"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "fields.0", "labels"),
					testAccCheckFakeTab(fake, "labels", "summary", "description"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "10100/10200",
				ImportStateVerify: true,
			},
			{
				// Someone reorders the tab in Jira: the next plan puts it back.
				PreConfig: func() {
					fake.SetFields("10100", "10200", "summary", "labels", "description")
				},
				Config:             testAccScreenTabFieldsConfig("labels", "summary", "description"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: testAccScreenTabFieldsConfig("labels", "summary", "description"),
				Check:  testAccCheckFakeTab(fake, "labels", "summary", "description"),
			},
		},
	})
}

func testAccCheckFakeTab(fake *jira.FakeScreenTabs, want ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := fake.Fields("10100", "10200"); !slices.Equal(got, want) {
			return fmt.Errorf("tab fields = %q, want %q", got, want)
		}
		return nil
	}
}

// TestAccScreenTabFieldsResource_changeTabID checks that a new tab_id plans an update,
// whether it is unknown at plan time, as from the atlassian_jira_screen data source
// while the screen is renamed, or known. An update that names another tab moves the
// fields there in one apply.
func TestAccScreenTabFieldsResource_changeTabID(t *testing.T) {
	fake := jira.NewFakeScreenTabs(t)
	fake.SetFields("10100", "10200", "summary")
	fake.SetFields("10100", "10201")

	t.Setenv("ATLASSIAN_URL", fake.URL())
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")

	const addr = "atlassian_jira_screen_tab_fields.t"
	// Changing rev makes terraform_data's output, and so tab_id, unknown at plan time.
	unknownTab := func(tabID string, rev int) string {
		return fmt.Sprintf(`
resource "terraform_data" "tab" {
  input = { tab_id = %q, rev = %d }
}

resource "atlassian_jira_screen_tab_fields" "t" {
  screen_id = "10100"
  tab_id    = terraform_data.tab.output.tab_id
  fields    = ["summary", "description"]
}
`, tabID, rev)
	}
	checkTab := func(tabID string, want ...string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			if got := fake.Fields("10100", tabID); !slices.Equal(got, want) {
				return fmt.Errorf("tab %s fields = %q, want %q", tabID, got, want)
			}
			return nil
		}
	}
	expectUpdate := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			for _, tabID := range []string{"10200", "10201"} {
				if got := fake.Fields("10100", tabID); len(got) != 0 {
					return fmt.Errorf("tab %s still holds %q after destroy", tabID, got)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: unknownTab("10200", 1),
				Check:  checkTab("10200", "summary", "description"),
			},
			{
				// Unknown at plan time, then the same tab: nothing changes in Jira.
				PreConfig: fake.ResetWrites,
				Config:    unknownTab("10200", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("tab_id")),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("id")),
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "10100/10200"),
					checkTab("10200", "summary", "description"),
					func(_ *terraform.State) error {
						if got := fake.Writes(); len(got) != 0 {
							return fmt.Errorf("writes = %q, want none", got)
						}
						return nil
					},
				),
			},
			{
				// Unknown at plan time, then another tab: the fields move in one apply.
				Config:           unknownTab("10201", 3),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "10100/10201"),
					resource.TestCheckResourceAttr(addr, "tab_id", "10201"),
					checkTab("10200"),
					checkTab("10201", "summary", "description"),
				),
			},
			{
				// Known at plan time: the fields move back, again as an update.
				Config:           testAccScreenTabFieldsConfig("summary", "description"),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "10100/10200"),
					checkTab("10200", "summary", "description"),
					checkTab("10201"),
				),
			},
		},
	})
}
