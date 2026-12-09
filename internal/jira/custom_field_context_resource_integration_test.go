package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// Contexts and options live on a custom field, so deleting the field deletes them. The
// atlassian_jira_custom_field sweeper removes leftover tf-acc-test- fields, and with
// them every context and option these tests create.

const (
	testIntegrationSelectType     = "com.atlassian.jira.plugin.system.customfieldtypes:select"
	testIntegrationSelectSearcher = "com.atlassian.jira.plugin.system.customfieldtypes:multiselectsearcher"
)

// testIntegrationSelectFieldConfig declares a single-select custom field named rName.
func testIntegrationSelectFieldConfig(rName string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_custom_field" "test" {
  name         = %q
  description  = "Integration test select field (run %s)"
  type         = %q
  searcher_key = %q
}
`, rName, testutil.RunID(), testIntegrationSelectType, testIntegrationSelectSearcher)
}

// testIntegrationContextProjectsConfig declares two projects and an issue type.
func testIntegrationContextProjectsConfig(rName, keyPrefix, leadAccountID string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_project" "a" {
  key              = "%sA"
  name             = "%s-a"
  project_type_key = "software"
  lead_account_id  = %q
}

resource "atlassian_jira_project" "b" {
  key              = "%sB"
  name             = "%s-b"
  project_type_key = "software"
  lead_account_id  = %q
}

resource "atlassian_jira_issue_type" "test" {
  name = %q
  type = "standard"
}
`, keyPrefix, rName, leadAccountID, keyPrefix, rName, leadAccountID, rName)
}

func testCheckCustomFieldContextTestDestroyed(s *terraform.State) error {
	if err := testCheckCustomFieldDestroyed(s); err != nil {
		return err
	}
	return testCheckProjectDestroyed(s)
}

// TestIntegrationCustomFieldContextResource_basic creates a context for one project and
// issue type, then moves it to another project and every issue type in place, which
// adds the new project before it removes the old one. Removing that last project fails
// at plan time, because the field's global context already covers every project and
// issue type. It also imports the context.
func TestIntegrationCustomFieldContextResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	keyPrefix := "TFC" + acctest.RandStringFromCharSet(4, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	leadAccountID := testIntegrationProjectLeadAccountID(t)

	const addr = "atlassian_jira_custom_field_context.test"
	base := testIntegrationSelectFieldConfig(rName) + testIntegrationContextProjectsConfig(rName, keyPrefix, leadAccountID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldContextTestDestroyed,
		Steps: []resource.TestStep{
			{
				Config: base + fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "test" {
  field_id       = atlassian_jira_custom_field.test.id
  name           = "%s-ctx"
  description    = "Project A, one issue type"
  project_ids    = [atlassian_jira_project.a.id]
  issue_type_ids = [atlassian_jira_issue_type.test.id]
}
`, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "context_id"),
					resource.TestCheckResourceAttr(addr, "description", "Project A, one issue type"),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(addr, "project_ids.*", "atlassian_jira_project.a", "id"),
					resource.TestCheckResourceAttr(addr, "issue_type_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(addr, "issue_type_ids.*", "atlassian_jira_issue_type.test", "id"),
				),
			},
			{
				Config: base + fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "test" {
  field_id    = atlassian_jira_custom_field.test.id
  name        = "%s-ctx-upd"
  project_ids = [atlassian_jira_project.b.id]
}
`, rName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", rName+"-ctx-upd"),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(addr, "project_ids.*", "atlassian_jira_project.b", "id"),
					resource.TestCheckResourceAttr(addr, "issue_type_ids.#", "0"),
				),
			},
			{
				Config: base + fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "test" {
  field_id = atlassian_jira_custom_field.test.id
  name     = "%s-ctx-upd"
}
`, rName),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Context cannot apply to every project`),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestIntegrationCustomFieldContextResource_adoptDefault imports the global context
// Jira creates with a field, found with `global = true`, changes its description, then
// renames it. The field exists before the import step, so the data source is read at
// plan time and the import block gets a known ID. Limiting the global context to a project fails at plan time, and
// destroying it leaves it to be deleted with the field, because Jira refuses both.
func TestIntegrationCustomFieldContextResource_adoptDefault(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	keyPrefix := "TFC" + acctest.RandStringFromCharSet(4, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	leadAccountID := testIntegrationProjectLeadAccountID(t)

	const addr = "atlassian_jira_custom_field_context.test"
	base := testIntegrationSelectFieldConfig(rName) + testIntegrationContextProjectsConfig(rName, keyPrefix, leadAccountID)
	defaultName := "Default field context for " + rName

	renamed := func(projects string) string {
		return base + fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "test" {
  field_id    = atlassian_jira_custom_field.test.id
  name        = "%s-all"
  project_ids = %s
}
`, rName, projects)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldContextTestDestroyed,
		Steps: []resource.TestStep{
			{
				Config: base,
			},
			{
				Config: base + fmt.Sprintf(`
data "atlassian_jira_custom_field_context" "default" {
  field_id = atlassian_jira_custom_field.test.id
  global   = true
}

import {
  to = atlassian_jira_custom_field_context.test
  id = data.atlassian_jira_custom_field_context.default.id
}

resource "atlassian_jira_custom_field_context" "test" {
  field_id    = atlassian_jira_custom_field.test.id
  name        = %q
  description = "Every project without its own context"
}
`, defaultName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "context_id", "data.atlassian_jira_custom_field_context.default", "context_id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.default", "name", defaultName),
					resource.TestCheckResourceAttr(addr, "description", "Every project without its own context"),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "0"),
				),
			},
			{
				Config: renamed(`[]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", rName+"-all"),
					resource.TestCheckResourceAttr(addr, "description", ""),
				),
			},
			{
				Config:      renamed(`[atlassian_jira_project.a.id]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Global context cannot be limited to projects`),
			},
		},
	})
}

// TestIntegrationCustomFieldContextResource_projectsDeletedInJira deletes a context's
// only project in Jira. Jira keeps the context, with no projects and not global.
// Terraform gives it another project, then the project is deleted again and the
// context is removed from the configuration: destroy deletes it in Jira rather than
// leaving it as if it were the global context.
func TestIntegrationCustomFieldContextResource_projectsDeletedInJira(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	keyPrefix := "TFC" + acctest.RandStringFromCharSet(4, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	leadAccountID := testIntegrationProjectLeadAccountID(t)
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}

	const addr = "atlassian_jira_custom_field_context.test"
	project := func(name string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_project" "%s" {
  key              = "%s%s"
  name             = "%s-%s"
  project_type_key = "software"
  lead_account_id  = %q
}
`, name, keyPrefix, strings.ToUpper(name), rName, name, leadAccountID)
	}
	contextFor := func(projectName string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "test" {
  field_id    = atlassian_jira_custom_field.test.id
  name        = "%s-ctx"
  project_ids = [atlassian_jira_project.%s.id]
}
`, rName, projectName)
	}
	field := testIntegrationSelectFieldConfig(rName)

	var fieldID, contextID, projectA, projectB string
	capture := func(s *terraform.State) error {
		ctxAttrs := s.RootModule().Resources[addr].Primary.Attributes
		fieldID, contextID = ctxAttrs["field_id"], ctxAttrs["context_id"]
		if rs, ok := s.RootModule().Resources["atlassian_jira_project.a"]; ok {
			projectA = rs.Primary.ID
		}
		if rs, ok := s.RootModule().Resources["atlassian_jira_project.b"]; ok {
			projectB = rs.Primary.ID
		}
		return nil
	}
	deleteProject := func(id string) {
		code, err := client.DeleteWithStatus(context.Background(), "/rest/api/3/project/"+id+"?enableUndo=false")
		if err != nil {
			t.Fatalf("deleting project %s: %d %s", id, code, err)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldContextTestDestroyed,
		Steps: []resource.TestStep{
			{
				Config: field + project("a") + project("b") + contextFor("a"),
				Check:  capture,
			},
			{
				PreConfig: func() { deleteProject(projectA) },
				Config:    field + project("b") + contextFor("b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(addr, "project_ids.*", "atlassian_jira_project.b", "id"),
					capture,
				),
			},
			{
				PreConfig: func() { deleteProject(projectB) },
				Config:    field,
				Check: func(_ *terraform.State) error {
					var page struct {
						Values []struct {
							ID string `json:"id"`
						} `json:"values"`
					}
					if err := client.Get(context.Background(), "/rest/api/3/field/"+fieldID+"/context", &page); err != nil {
						return err
					}
					for _, c := range page.Values {
						if c.ID == contextID {
							return fmt.Errorf("context %s of field %s is still in Jira after destroy", contextID, fieldID)
						}
					}
					return nil
				},
			},
		},
	})
}

// TestIntegrationCustomFieldContextOptionsResource_basic puts options on a field's
// default context, reorders, disables, adds and removes them, imports them, and reads
// them back through the data source.
func TestIntegrationCustomFieldContextOptionsResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	const addr = "atlassian_jira_custom_field_context_options.test"
	base := testIntegrationSelectFieldConfig(rName) + fmt.Sprintf(`
data "atlassian_jira_custom_field_context" "default" {
  field_id = atlassian_jira_custom_field.test.id
  name     = "Default field context for %s"
}
`, rName)

	options := func(list string) string {
		return base + fmt.Sprintf(`
resource "atlassian_jira_custom_field_context_options" "test" {
  field_id   = atlassian_jira_custom_field.test.id
  context_id = data.atlassian_jira_custom_field_context.default.context_id
  options    = %s
}

data "atlassian_jira_custom_field_context" "after" {
  field_id   = atlassian_jira_custom_field.test.id
  name       = "Default field context for %s"
  depends_on = [atlassian_jira_custom_field_context_options.test]
}
`, list, rName)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldDestroyed,
		Steps: []resource.TestStep{
			{
				Config: options(`[
    { value = "S" },
    { value = "M" },
    { value = "L" },
  ]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "options.#", "3"),
					resource.TestCheckResourceAttr(addr, "options.0.value", "S"),
					resource.TestCheckResourceAttr(addr, "options.2.value", "L"),
					resource.TestCheckResourceAttrSet(addr, "option_ids.M"),
				),
			},
			{
				Config: options(`[
    { value = "L" },
    { value = "S", disabled = true },
    { value = "M" },
  ]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "options.0.value", "L"),
					resource.TestCheckResourceAttr(addr, "options.1.value", "S"),
					resource.TestCheckResourceAttr(addr, "options.1.disabled", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.after", "options.0.value", "L"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.after", "options.1.disabled", "true"),
				),
			},
			{
				Config: options(`[
    { value = "XL" },
    { value = "L" },
    { value = "S", disabled = true },
  ]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "options.#", "3"),
					resource.TestCheckResourceAttr(addr, "options.0.value", "XL"),
					resource.TestCheckResourceAttrSet(addr, "option_ids.XL"),
					resource.TestCheckNoResourceAttr(addr, "option_ids.M"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.after", "options.#", "3"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestIntegrationCustomFieldContextOptionsResource_cascading removes a first-level option
// of a cascading select that has a second-level option. Jira deletes an option only once
// it has no second-level options, so the resource deletes those first, on update and on
// destroy. Second-level options of the options it keeps stay.
func TestIntegrationCustomFieldContextOptionsResource_cascading(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}

	const addr = "atlassian_jira_custom_field_context_options.test"
	options := func(list string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_custom_field" "test" {
  name         = %q
  description  = "Integration test cascading select field (run %s)"
  type         = "com.atlassian.jira.plugin.system.customfieldtypes:cascadingselect"
  searcher_key = "com.atlassian.jira.plugin.system.customfieldtypes:cascadingselectsearcher"
}

data "atlassian_jira_custom_field_context" "default" {
  field_id = atlassian_jira_custom_field.test.id
  name     = "Default field context for %s"
}

resource "atlassian_jira_custom_field_context_options" "test" {
  field_id   = atlassian_jira_custom_field.test.id
  context_id = data.atlassian_jira_custom_field_context.default.context_id
  options    = %s
}
`, rName, testutil.RunID(), rName, list)
	}

	var optionsPath, eastID, westID string
	type option struct {
		ID       string `json:"id,omitempty"`
		Value    string `json:"value"`
		Disabled bool   `json:"disabled"`
		OptionID string `json:"optionId,omitempty"`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldDestroyed,
		Steps: []resource.TestStep{
			{
				Config: options(`[{ value = "East" }, { value = "West" }]`),
				Check: func(s *terraform.State) error {
					rs, ok := s.RootModule().Resources[addr]
					if !ok {
						return fmt.Errorf("%s not in state", addr)
					}
					attrs := rs.Primary.Attributes
					optionsPath = fmt.Sprintf("/rest/api/3/field/%s/context/%s/option", attrs["field_id"], attrs["context_id"])
					eastID, westID = attrs["option_ids.East"], attrs["option_ids.West"]
					if eastID == "" || westID == "" {
						return fmt.Errorf("option_ids = East %q, West %q, want both", eastID, westID)
					}
					return nil
				},
			},
			{
				PreConfig: func() {
					children := []option{{Value: "New York", OptionID: eastID}, {Value: "California", OptionID: westID}}
					if err := client.Post(context.Background(), optionsPath, map[string]any{"options": children}, nil); err != nil {
						t.Fatalf("adding second-level options: %s", err)
					}
				},
				Config: options(`[{ value = "West" }]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "options.#", "1"),
					resource.TestCheckResourceAttr(addr, "options.0.value", "West"),
					func(_ *terraform.State) error {
						raw, err := client.GetAllPages(context.Background(), optionsPath)
						if err != nil {
							return err
						}
						var got []string
						for _, item := range raw {
							var o option
							if err := json.Unmarshal(item, &o); err != nil {
								return err
							}
							got = append(got, o.Value)
						}
						if want := []string{"West", "California"}; !slices.Equal(got, want) {
							return fmt.Errorf("options in Jira = %q, want %q", got, want)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestIntegrationCustomFieldContextDataSource_fieldWithoutOptions reads the default
// context of a text field. Jira answers its options request with 400, and the data
// source reports an empty list.
func TestIntegrationCustomFieldContextDataSource_fieldWithoutOptions(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	const addr = "data.atlassian_jira_custom_field_context.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckCustomFieldDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_custom_field" "test" {
  name         = %q
  type         = "com.atlassian.jira.plugin.system.customfieldtypes:textfield"
  searcher_key = %q
}

data "atlassian_jira_custom_field_context" "test" {
  field_id = atlassian_jira_custom_field.test.id
  name     = "Default field context for %s"
}
`, rName, testIntegrationTextSearcher, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "context_id"),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "0"),
					resource.TestCheckResourceAttr(addr, "issue_type_ids.#", "0"),
					resource.TestCheckResourceAttr(addr, "options.#", "0"),
				),
			},
		},
	})
}
