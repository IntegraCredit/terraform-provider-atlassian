package jira_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const projectFieldSchemeAddr = "atlassian_jira_project_field_scheme.t"

func checkFakeProjectScheme(fake interface{ ProjectScheme(string) string }, projectID, want string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := fake.ProjectScheme(projectID); got != want {
			return fmt.Errorf("project %s uses field scheme %q, want %q", projectID, got, want)
		}
		return nil
	}
}

func projectFieldSchemeConfig(schemeID string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_project_field_scheme" "t" {
  project_id      = "10400"
  field_scheme_id = %q
}
`, schemeID)
}

func TestAccProjectFieldSchemeResource_lifecycle(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	fake.AddProject("10400")
	first := fake.CreateScheme("First")
	second := fake.CreateScheme("Second")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeProjectScheme(fake, "10400", "1"),
		Steps: []resource.TestStep{
			{
				Config: projectFieldSchemeConfig(first),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(projectFieldSchemeAddr, "field_scheme_id", first),
					checkFakeProjectScheme(fake, "10400", first),
				),
			},
			{
				// A new scheme is assigned in place.
				Config: projectFieldSchemeConfig(second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(projectFieldSchemeAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: checkFakeProjectScheme(fake, "10400", second),
			},
			{
				// A scheme changed in Jira shows as an update back.
				PreConfig: func() { fake.SetProjectScheme("10400", first) },
				Config:    projectFieldSchemeConfig(second),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(projectFieldSchemeAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: checkFakeProjectScheme(fake, "10400", second),
			},
			{
				ResourceName:                         projectFieldSchemeAddr,
				ImportState:                          true,
				ImportStateId:                        "10400",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
			},
			{
				ResourceName:  projectFieldSchemeAddr,
				ImportState:   true,
				ImportStateId: "PROJ",
				ExpectError:   regexp.MustCompile(`Expected the numeric ID of a project`),
			},
		},
	})
}

// A project deleted in Jira drops out of state and is planned again; destroying
// the association then only warns.
func TestAccProjectFieldSchemeResource_projectDeleted(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	fake.AddProject("10400")
	scheme := fake.CreateScheme("Gone")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: projectFieldSchemeConfig(scheme),
				Check:  checkFakeProjectScheme(fake, "10400", scheme),
			},
			{
				PreConfig:          func() { fake.DeleteProject("10400") },
				Config:             projectFieldSchemeConfig(scheme),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccProjectFieldSchemeResource_unknownScheme(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	fake.AddProject("10400")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      projectFieldSchemeConfig("999"),
				ExpectError: regexp.MustCompile(`Field scheme\s+#999 doesn.t exist`),
			},
		},
	})
}
