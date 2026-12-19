package jira_test

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const switchLinkAddress = "atlassian_jira_project_workflow_scheme.test"

// schemeSwitchTestConfig adds to the statuses and workflows of
// schemeUpdateTestConfig's first stage a scheme whose default is the short
// workflow, and, with withProject, a project that uses the scheme named by
// scheme: "test", whose workflows are all full, or "short". Each issue type
// in mapped has its issues in doing go to todo.
func schemeSwitchTestConfig(name, projectKey, leadAccountID, issueTypeID, subtaskTypeID, scheme string, mapped []string, withProject bool) string {
	config := schemeUpdateTestConfig(name, projectKey, leadAccountID, issueTypeID, subtaskTypeID, 0, false) + fmt.Sprintf(`
resource "atlassian_jira_workflow_scheme" "short" {
  name             = "%[1]s-short"
  description      = "Integration test (run %[2]s)"
  default_workflow = atlassian_jira_workflow.short.name
}
`, name, testutil.RunID())
	if !withProject {
		return config
	}

	mappings := ""
	if len(mapped) > 0 {
		var entries []string
		for _, id := range mapped {
			entries = append(entries, fmt.Sprintf(`{
    issue_type_id = %q
    old_status_id = atlassian_jira_status.doing.id
    new_status_id = atlassian_jira_status.todo.id
  }`, id))
		}
		mappings = "\n  status_mappings = [" + strings.Join(entries, ", ") + "]\n"
	}
	return config + fmt.Sprintf(`
resource "atlassian_jira_project" "test" {
  key              = %q
  name             = %q
  project_type_key = "software"
  lead_account_id  = %q
}

resource "atlassian_jira_project_workflow_scheme" "test" {
  project_id         = atlassian_jira_project.test.id
  workflow_scheme_id = atlassian_jira_workflow_scheme.%s.id
%s}
`, projectKey, name, leadAccountID, scheme, mappings)
}

// TestIntegrationProjectWorkflowSchemeResource_switchInUse switches a project
// that has an issue in doing to a scheme whose workflow has no doing. The
// switch fails, before Jira changes anything, until status mappings say where
// the issues of each of the project's issue types go, the sub-task one
// included, which has no issues. With them, Jira switches the project and
// moves the issue. Removing the mappings changes nothing in Jira, and the
// switch back to the full scheme needs none.
func TestIntegrationProjectWorkflowSchemeResource_switchInUse(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	projectKey := "TFACC" + acctest.RandStringFromCharSet(5, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")

	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	leadAccountID, err := getTestAccountID(context.Background(), client)
	if err != nil {
		t.Fatalf("getting account ID: %s", err)
	}
	issueTypeID, err := standardIssueTypeID(client)
	if err != nil {
		t.Fatal(err)
	}
	subtaskTypeID, err := subtaskIssueTypeID(client)
	if err != nil {
		t.Fatal(err)
	}
	// Both issue types in the order of Jira's numeric IDs, as the provider lists them.
	issueTypes := []string{issueTypeID, subtaskTypeID}
	slices.SortFunc(issueTypes, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })

	objects := &schemeUpdateObjects{}
	shortScheme := ""
	t.Cleanup(func() {
		if err := objects.deleteProject(client); err != nil {
			t.Logf("cleanup: %s", err)
		}
		if shortScheme != "" {
			if _, err := client.DeleteWithStatus(context.Background(),
				"/rest/api/3/workflowscheme/"+atlassian.PathEscape(shortScheme)); err != nil {
				t.Logf("cleanup: %s", err)
			}
		}
		objects.cleanup(t, client)
	})
	var issue *inUseIssue

	config := func(scheme string, mapped ...string) string {
		return schemeSwitchTestConfig(rName, projectKey, leadAccountID, issueTypeID, subtaskTypeID, scheme, mapped, true)
	}
	update := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(switchLinkAddress, plancheck.ResourceActionUpdate)},
	}

	record := func(s *terraform.State) error {
		if err := objects.record(s); err != nil {
			return err
		}
		rs, ok := s.RootModule().Resources["atlassian_jira_workflow_scheme.short"]
		if !ok {
			return fmt.Errorf("atlassian_jira_workflow_scheme.short not in state")
		}
		shortScheme = rs.Primary.ID
		return nil
	}

	issueIn := func(status string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			got, err := issue.status()
			if err != nil {
				return err
			}
			if want := s.RootModule().Resources["atlassian_jira_status."+status].Primary.ID; got != want {
				return fmt.Errorf("%s is in status %s, want %s (%s)", issue.key, got, status, want)
			}
			return nil
		}
	}

	// projectOnScheme checks the project's scheme as Jira holds it, and that
	// the state records the same one.
	projectOnScheme := func(scheme string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttrPair(switchLinkAddress, "workflow_scheme_id", "atlassian_jira_workflow_scheme."+scheme, "id"),
			func(s *terraform.State) error {
				projectID := s.RootModule().Resources["atlassian_jira_project.test"].Primary.ID
				want := s.RootModule().Resources["atlassian_jira_workflow_scheme."+scheme].Primary.ID
				var page struct {
					Values []struct {
						WorkflowScheme struct {
							ID int64 `json:"id"`
						} `json:"workflowScheme"`
					} `json:"values"`
				}
				if err := client.Get(context.Background(),
					"/rest/api/3/workflowscheme/project?projectId="+atlassian.QueryEscape(projectID), &page); err != nil {
					return err
				}
				if len(page.Values) != 1 || fmt.Sprint(page.Values[0].WorkflowScheme.ID) != want {
					return fmt.Errorf("project %s has workflow schemes %+v, want %s (%s)", projectID, page.Values, want, scheme)
				}
				return nil
			},
		)
	}

	// The missing mappings name both issue types, the sub-task one with no issues.
	missing := `(?s)Status mappings needed`
	for _, id := range issueTypes {
		missing += fmt.Sprintf(`.*issue type %s, status \d+ \(%s-doing\)`, id, rName)
	}
	missing += `.*Nothing was changed in Jira`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		// The destroy deleted everything, so the cleanup has nothing left to do.
		CheckDestroy: func(s *terraform.State) error {
			if err := testCheckWorkflowDestroyed(s); err != nil {
				return err
			}
			*objects = schemeUpdateObjects{}
			shortScheme = ""
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("test"),
				Check:  resource.ComposeAggregateTestCheckFunc(record, projectOnScheme("test")),
			},
			// With an issue in doing, the switch needs mappings for both issue types.
			{
				PreConfig: func() {
					ids, err := projectIssueTypeIDs(client, projectKey)
					if err != nil {
						t.Fatal(err)
					}
					if want := slices.Sorted(slices.Values(issueTypes)); !slices.Equal(ids, want) {
						t.Fatalf("project %s has issue types %v; the test expects only %v", projectKey, ids, want)
					}
					if issue, err = createIssueOfType(client, projectKey, issueTypeID); err != nil {
						t.Fatal(err)
					}
					if err := issue.transition("11"); err != nil {
						t.Fatal(err)
					}
				},
				Config:      config("short"),
				ExpectError: regexp.MustCompile(missing),
			},
			{
				Config:           config("test"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.ComposeAggregateTestCheckFunc(issueIn("doing"), projectOnScheme("test")),
			},
			// With the mappings, Jira switches the project and moves the issue to todo.
			{
				Config:           config("short", issueTypes...),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(switchLinkAddress, "status_mappings.#", "2"),
					issueIn("todo"),
					projectOnScheme("short"),
				),
			},
			{
				Config:   config("short", issueTypes...),
				PlanOnly: true,
			},
			// Removing the mappings changes nothing in Jira.
			{
				Config:           config("short"),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(switchLinkAddress, "status_mappings.#"),
					projectOnScheme("short"),
				),
			},
			// The full workflow has every status of the short one, so the switch
			// back needs no mappings, and the issue stays in todo.
			{
				Config:           config("test"),
				ConfigPlanChecks: update,
				Check:            resource.ComposeAggregateTestCheckFunc(issueIn("todo"), projectOnScheme("test")),
			},
			{
				ResourceName:                         switchLinkAddress,
				ImportState:                          true,
				ImportStateIdFunc:                    testProjectWorkflowSchemeImportID,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
			},
			// Delete the project for good, so the destroy can delete the
			// schemes. The refresh finds the project and its scheme
			// assignment gone, and the rest has nothing to change.
			{
				PreConfig: func() {
					if err := objects.deleteProject(client); err != nil {
						t.Fatal(err)
					}
				},
				Config: schemeSwitchTestConfig(rName, projectKey, leadAccountID, issueTypeID, subtaskTypeID, "test", nil, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
