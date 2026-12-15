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
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	resource.AddTestSweepers("atlassian_jira_project_field_scheme", &resource.Sweeper{
		Name: "atlassian_jira_project_field_scheme",
		F:    sweepProjectFieldSchemes,
	})
	resource.AddTestSweepers("atlassian_jira_field_scheme", &resource.Sweeper{
		Name:         "atlassian_jira_field_scheme",
		Dependencies: []string{"atlassian_jira_project_field_scheme", "atlassian_jira_project"},
		F:            sweepFieldSchemes,
	})
}

func sweepProjectFieldSchemes(_ string) error {
	// Project associations go away when the test projects are deleted.
	return nil
}

func sweepFieldSchemes(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}

	ctx := context.Background()

	allValues, err := client.GetAllPages(ctx, "/rest/api/3/config/fieldschemes")
	if err != nil {
		return fmt.Errorf("listing field schemes for sweep: %w", err)
	}

	for _, raw := range allValues {
		var scheme struct {
			ID   json.Number `json:"id"`
			Name string      `json:"name"`
		}
		if err := json.Unmarshal(raw, &scheme); err != nil {
			continue
		}
		if !strings.HasPrefix(scheme.Name, "tf-acc-test-") {
			continue
		}

		delPath := fmt.Sprintf("/rest/api/3/config/fieldschemes/%s", atlassian.PathEscape(scheme.ID.String()))
		_, delErr := client.DeleteWithStatus(ctx, delPath)
		if delErr != nil {
			fmt.Printf("[WARN] Failed to delete field scheme %q (%s): %s\n", scheme.Name, scheme.ID, delErr)
		}
	}

	return nil
}

func testCheckFieldSchemeDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client: %w", err)
	}

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_field_scheme" {
			continue
		}
		var scheme json.RawMessage
		status, err := client.GetWithStatus(context.Background(),
			fmt.Sprintf("/rest/api/3/config/fieldschemes/%s", atlassian.PathEscape(rs.Primary.ID)), &scheme)
		if status == http.StatusNotFound {
			continue
		}
		if err != nil {
			return fmt.Errorf("checking field scheme %s: %w", rs.Primary.ID, err)
		}
		return fmt.Errorf("field scheme %s still exists", rs.Primary.ID)
	}
	return nil
}

// testIntegrationFieldSchemeWorkTypes creates two work types, so the test does not
// depend on the names a site gives its own.
func testIntegrationFieldSchemeWorkTypes(name string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_issue_type" "a" {
  name        = "%[1]s-a"
  description = "Integration test (run %[2]s)"
  type        = "standard"
}

resource "atlassian_jira_issue_type" "b" {
  name        = "%[1]s-b"
  description = "Integration test (run %[2]s)"
  type        = "standard"
}
`, name, testutil.RunID())
}

func TestIntegrationFieldSchemeResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	addr := "atlassian_jira_field_scheme.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckFieldSchemeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testIntegrationFieldSchemeWorkTypes(rName) + fmt.Sprintf(`
resource "atlassian_jira_custom_field" "notes" {
  name = "%[1]s-notes"
  type = "com.atlassian.jira.plugin.system.customfieldtypes:textarea"
}

resource "atlassian_jira_field_scheme" "test" {
  name        = %[1]q
  description = "Integration test (run %[2]s)"
  fields = {
    reporter = { required = true }
    labels = {
      available_on = [atlassian_jira_issue_type.a.id, atlassian_jira_issue_type.b.id]
      work_type_overrides = {
        (atlassian_jira_issue_type.b.id) = { required = true, description = "Tag b" }
      }
    }
    (atlassian_jira_custom_field.notes.id) = {
      renderer_type = "atlassian-wiki-renderer"
    }
  }
}

data "atlassian_jira_field_scheme" "test" {
  name = atlassian_jira_field_scheme.test.name
}
`, rName, testutil.RunID()),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "fields.%", "3"),
					resource.TestCheckResourceAttr(addr, "fields.reporter.required", "true"),
					resource.TestCheckResourceAttr(addr, "fields.labels.available_on.#", "2"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_field_scheme.test", "id", addr, "id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.test", "is_default", "false"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.test", "fields.summary.required", "true"),
				),
			},
			{
				Config: testIntegrationFieldSchemeWorkTypes(rName) + fmt.Sprintf(`
resource "atlassian_jira_field_scheme" "test" {
  name = "%[1]s-upd"
  fields = {
    reporter = { required = true }
    duedate  = { required = true, description = "When it is due" }
    labels = {
      work_type_overrides = {
        (atlassian_jira_issue_type.a.id) = { description = "Tag a" }
      }
    }
  }
}
`, rName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", rName+"-upd"),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "fields.%", "3"),
					resource.TestCheckNoResourceAttr(addr, "fields.labels.available_on"),
					resource.TestCheckResourceAttr(addr, "fields.labels.work_type_overrides.%", "1"),
				),
			},
			{
				// An import reads every field, including the ones Jira keeps in
				// every scheme.
				ResourceName: addr,
				ImportState:  true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d states, want 1", len(states))
					}
					a := states[0].Attributes
					want := map[string]string{
						"name":                                rName + "-upd",
						"fields.summary.required":             "true",
						"fields.reporter.required":            "true",
						"fields.duedate.description":          "When it is due",
						"fields.labels.required":              "false",
						"fields.labels.work_type_overrides.%": "1",
					}
					for k, v := range want {
						if a[k] != v {
							return fmt.Errorf("imported %s = %q, want %q", k, a[k], v)
						}
					}
					return nil
				},
			},
		},
	})
}

func TestIntegrationProjectFieldSchemeResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)

	rName := acctest.RandomWithPrefix("tf-acc-test")
	projectKey := fmt.Sprintf("TFACC%s", acctest.RandStringFromCharSet(5, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
	addr := "atlassian_jira_project_field_scheme.test"

	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	leadAccountID, err := getTestAccountID(context.Background(), client)
	if err != nil {
		t.Fatalf("getting account ID: %s", err)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckFieldSchemeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testIntegrationProjectFieldSchemeConfig(projectKey, rName, leadAccountID, "test"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "project_id", "atlassian_jira_project.test", "id"),
					resource.TestCheckResourceAttrPair(addr, "field_scheme_id", "atlassian_jira_field_scheme.test", "id"),
				),
			},
			{
				// Switching schemes is one in-place assignment.
				Config: testIntegrationProjectFieldSchemeConfig(projectKey, rName, leadAccountID, "other"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttrPair(addr, "field_scheme_id", "atlassian_jira_field_scheme.other", "id"),
			},
			{
				ResourceName: addr,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[addr]
					if !ok {
						return "", fmt.Errorf("%s not in state", addr)
					}
					return rs.Primary.Attributes["project_id"], nil
				},
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
			},
		},
	})
}

// testIntegrationProjectFieldSchemeConfig creates a project and two field schemes,
// and assigns the one named by scheme ("test" or "other").
func testIntegrationProjectFieldSchemeConfig(projectKey, name, leadAccountID, scheme string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_project" "test" {
  key              = %[1]q
  name             = %[2]q
  project_type_key = "software"
  lead_account_id  = %[3]q
}

resource "atlassian_jira_field_scheme" "test" {
  name        = "%[2]s-fs"
  description = "Integration test (run %[4]s)"
  fields = {
    reporter = { required = true }
  }
}

resource "atlassian_jira_field_scheme" "other" {
  name        = "%[2]s-fs-other"
  description = "Integration test (run %[4]s)"
  fields = {
    reporter = { required = true }
    labels   = {}
  }
}

resource "atlassian_jira_project_field_scheme" "test" {
  project_id      = atlassian_jira_project.test.id
  field_scheme_id = atlassian_jira_field_scheme.%[5]s.id
}
`, projectKey, name, leadAccountID, testutil.RunID(), scheme)
}
