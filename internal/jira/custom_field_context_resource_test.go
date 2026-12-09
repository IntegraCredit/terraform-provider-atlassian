package jira_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const testContextFieldID = "customfield_10100"

func useFakeContexts(t *testing.T) *jira.FakeCustomFieldContexts {
	t.Helper()
	fake := jira.NewFakeCustomFieldContexts(t)
	t.Setenv("ATLASSIAN_URL", fake.URL())
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return fake
}

func testAccCustomFieldContextConfig(name, projects, issueTypes string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "t" {
  field_id       = %q
  name           = %q
  project_ids    = %s
  issue_type_ids = %s
}
`, testContextFieldID, name, projects, issueTypes)
}

// TestAccCustomFieldContextResource_basic creates a context next to the field's
// default one, moves it to another project in place, imports it, and deletes it on
// destroy.
func TestAccCustomFieldContextResource_basic(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")

	const addr = "atlassian_jira_custom_field_context.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if got := fake.ContextIDs(testContextFieldID); !slices.Equal(got, []string{defaultID}) {
				return fmt.Errorf("contexts after destroy = %q, want only the default %s", got, defaultID)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextConfig("Size: DEV", `["10001"]`, `["10000"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "context_id"),
					resource.TestCheckResourceAttrWith(addr, "id", func(id string) error {
						if !strings.HasPrefix(id, testContextFieldID+"/") || id == testContextFieldID+"/" {
							return fmt.Errorf("id = %q, want %s/{context_id}", id, testContextFieldID)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr(addr, "project_ids.*", "10001"),
					resource.TestCheckTypeSetElemAttr(addr, "issue_type_ids.*", "10000"),
				),
			},
			{
				Config: testAccCustomFieldContextConfig("Size: DEV only", `["10002"]`, `[]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "Size: DEV only"),
					resource.TestCheckTypeSetElemAttr(addr, "project_ids.*", "10002"),
					resource.TestCheckResourceAttr(addr, "issue_type_ids.#", "0"),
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

// TestAccCustomFieldContextResource_adoptDefault imports the global context Jira
// creates with a field, found through the data source with `global = true`, and renames
// it. A plan that limits the global context to projects fails, and destroying it leaves
// it in Jira, as Jira refuses both. A new field_id with projects is allowed: it replaces
// the global context with a project context on the other field.
func TestAccCustomFieldContextResource_adoptDefault(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")
	const otherFieldID = "customfield_10101"
	otherDefaultID := fake.AddField(otherFieldID, "Effort")

	const addr = "atlassian_jira_custom_field_context.t"

	adopt := fmt.Sprintf(`
data "atlassian_jira_custom_field_context" "default" {
  field_id = %q
  global   = true
}

import {
  to = atlassian_jira_custom_field_context.t
  id = data.atlassian_jira_custom_field_context.default.id
}

resource "atlassian_jira_custom_field_context" "t" {
  field_id    = %q
  name        = "Size: all projects"
  description = "Sizes for every project without its own context."
}
`, testContextFieldID, testContextFieldID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if got := fake.ContextIDs(otherFieldID); !slices.Equal(got, []string{otherDefaultID}) {
				return fmt.Errorf("contexts of %s after destroy = %q, want only the default %s", otherFieldID, got, otherDefaultID)
			}
			return testAccCheckFakeContext(fake, defaultID, "Size: all projects")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: adopt,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "context_id", defaultID),
					resource.TestCheckResourceAttr(addr, "description", "Sizes for every project without its own context."),
					testAccCheckFakeContext(fake, defaultID, "Size: all projects"),
				),
			},
			{
				Config:      testAccCustomFieldContextConfig("Size: all projects", `["10001"]`, `[]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Global context cannot be limited to projects`),
			},
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_custom_field_context" "t" {
  field_id    = %q
  name        = "Effort: DEV"
  project_ids = ["10001"]
}
`, otherFieldID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "field_id", otherFieldID),
					resource.TestCheckTypeSetElemAttr(addr, "project_ids.*", "10001"),
					testAccCheckFakeContext(fake, defaultID, "Size: all projects"),
				),
			},
		},
	})
}

// testAccCheckOnlyDefaultContext checks that the field has only its default context
// left, so destroy deleted the others.
func testAccCheckOnlyDefaultContext(fake *jira.FakeCustomFieldContexts, defaultID string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := fake.ContextIDs(testContextFieldID); !slices.Equal(got, []string{defaultID}) {
			return fmt.Errorf("contexts after destroy = %q, want only the default %s", got, defaultID)
		}
		return nil
	}
}

// TestAccCustomFieldContextResource_projectsDeletedInJira covers a context whose only
// project is deleted in Jira. Jira keeps it, with no projects and not global. Terraform
// can give it a project again, and destroy deletes it rather than leaving it as the
// global context.
func TestAccCustomFieldContextResource_projectsDeletedInJira(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")

	const addr = "atlassian_jira_custom_field_context.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnlyDefaultContext(fake, defaultID),
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextConfig("Size: DEV", `["10001"]`, `[]`),
			},
			{
				PreConfig: func() { fake.DropProject("10001") },
				Config:    testAccCustomFieldContextConfig("Size: DEV", `["10002"]`, `[]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckTypeSetElemAttr(addr, "project_ids.*", "10002"),
			},
			{
				PreConfig: func() { fake.DropProject("10002") },
				Config:    testAccCustomFieldContextConfig("Size: DEV", `["10002"]`, `[]`),
				Destroy:   true,
			},
		},
	})
}

// TestAccCustomFieldContextResource_lastProjectForSomeIssueTypes removes the last project
// of a context for one issue type. It then applies to every project for that issue type,
// which the global context, for every issue type, does not clash with. Unlike the global
// context, it can get projects again and be deleted.
func TestAccCustomFieldContextResource_lastProjectForSomeIssueTypes(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")

	const addr = "atlassian_jira_custom_field_context.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckOnlyDefaultContext(fake, defaultID),
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextConfig("Size: epics", `["10001"]`, `["10000"]`),
			},
			{
				Config: testAccCustomFieldContextConfig("Size: epics", `[]`, `["10000"]`),
				Check:  resource.TestCheckResourceAttr(addr, "project_ids.#", "0"),
			},
			{
				Config: testAccCustomFieldContextConfig("Size: epics", `["10002"]`, `["10000"]`),
				Check:  resource.TestCheckTypeSetElemAttr(addr, "project_ids.*", "10002"),
			},
		},
	})
}

// TestAccCustomFieldContextResource_lastProjectClash fails the plan that removes a
// context's last project when another context already applies to every project for an
// issue type it has: the global context for every issue type, or a context for one.
func TestAccCustomFieldContextResource_lastProjectClash(t *testing.T) {
	for _, tc := range []struct {
		name       string
		issueTypes string
		seed       func(fake *jira.FakeCustomFieldContexts)
	}{
		{name: "global context", issueTypes: `[]`},
		{name: "context for one issue type", issueTypes: `["10000", "10003"]`, seed: func(fake *jira.FakeCustomFieldContexts) {
			fake.AddContext(testContextFieldID, "Size: all epics", nil, []string{"10000"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeContexts(t)
			fake.AddField(testContextFieldID, "Size")
			if tc.seed != nil {
				tc.seed(fake)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: testAccCustomFieldContextConfig("Size: DEV", `["10001"]`, tc.issueTypes),
					},
					{
						Config:      testAccCustomFieldContextConfig("Size: DEV", `[]`, tc.issueTypes),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(`Context cannot apply to every project`),
					},
				},
			})
		})
	}
}

func testAccCheckFakeContext(fake *jira.FakeCustomFieldContexts, contextID, wantName string, wantProjects ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		name, projects, _, ok := fake.Context(contextID)
		if !ok || name != wantName || !slices.Equal(projects, wantProjects) {
			return fmt.Errorf("context %s = %q on %q (exists %v), want %q on %q", contextID, name, projects, ok, wantName, wantProjects)
		}
		return nil
	}
}

func testAccCustomFieldContextOptionsConfig(contextID string, options string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_custom_field_context_options" "t" {
  field_id   = %q
  context_id = %q
  options    = %s
}
`, testContextFieldID, contextID, options)
}

// TestAccCustomFieldContextOptionsResource_basic sets options, reorders and disables
// them in place without new IDs, imports them, detects an out-of-band change, and
// deletes the listed options on destroy.
func TestAccCustomFieldContextOptionsResource_basic(t *testing.T) {
	fake := useFakeContexts(t)
	contextID := fake.AddField(testContextFieldID, "Size")

	const addr = "atlassian_jira_custom_field_context_options.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if got := fake.Options(contextID); len(got) != 0 {
				return fmt.Errorf("options after destroy = %v, want none", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "S" },
    { value = "M" },
    { value = "L" },
  ]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", testContextFieldID+"/"+contextID),
					resource.TestCheckResourceAttr(addr, "options.#", "3"),
					resource.TestCheckResourceAttr(addr, "options.0.value", "S"),
					resource.TestCheckResourceAttr(addr, "options.0.disabled", "false"),
					resource.TestCheckResourceAttrSet(addr, "option_ids.S"),
					testAccCheckFakeOptions(fake, contextID, "S", "M", "L"),
				),
			},
			{
				// A reorder and a disabled flag keep every option's ID, so the plan knows them.
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "L" },
    { value = "S", disabled = true },
    { value = "M" },
  ]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("option_ids"), knownvalue.MapSizeExact(3)),
					},
				},
				Check: testAccCheckFakeOptions(fake, contextID, "L", "S (disabled)", "M"),
			},
			{
				// A new value leaves the IDs unknown until the apply.
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "L" },
    { value = "S", disabled = true },
    { value = "XL" },
  ]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("option_ids")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "option_ids.XL"),
					resource.TestCheckNoResourceAttr(addr, "option_ids.M"),
					testAccCheckFakeOptions(fake, contextID, "L", "S (disabled)", "XL"),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     testContextFieldID + "/" + contextID,
				ImportStateVerify: true,
			},
			{
				// Someone adds an option in Jira: the next plan removes it.
				PreConfig: func() {
					opts := fake.Options(contextID)
					fake.SetOptions(contextID, append(opts, jira.FakeFieldOption{Value: "XXL"})...)
				},
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "L" },
    { value = "S", disabled = true },
    { value = "XL" },
  ]`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "L" },
    { value = "S", disabled = true },
    { value = "XL" },
  ]`),
				Check: testAccCheckFakeOptions(fake, contextID, "L", "S (disabled)", "XL"),
			},
		},
	})
}

func TestAccCustomFieldContextOptionsResource_duplicateValues(t *testing.T) {
	fake := useFakeContexts(t)
	contextID := fake.AddField(testContextFieldID, "Size")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextOptionsConfig(contextID, `[
    { value = "S" },
    { value = "S", disabled = true },
  ]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Duplicate option value`),
			},
		},
	})
}

func TestAccCustomFieldContextDataSource_basic(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")
	fake.SetOptions(defaultID, jira.FakeFieldOption{Value: "S"}, jira.FakeFieldOption{Value: "M", Disabled: true})
	scopedID := fake.AddContext(testContextFieldID, "DEV", []string{"10001"}, []string{"10000"})

	const addr = "data.atlassian_jira_custom_field_context.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
data "atlassian_jira_custom_field_context" "t" {
  field_id = %q
  name     = "Default field context for Size"
}

data "atlassian_jira_custom_field_context" "scoped" {
  field_id = %q
  name     = "DEV"
}

data "atlassian_jira_custom_field_context" "global" {
  field_id = %q
  global   = true
}
`, testContextFieldID, testContextFieldID, testContextFieldID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", testContextFieldID+"/"+defaultID),
					resource.TestCheckResourceAttr(addr, "context_id", defaultID),
					resource.TestCheckResourceAttr(addr, "description", "Default field context generated by Jira"),
					resource.TestCheckResourceAttr(addr, "project_ids.#", "0"),
					resource.TestCheckResourceAttr(addr, "options.#", "2"),
					resource.TestCheckResourceAttr(addr, "options.1.value", "M"),
					resource.TestCheckResourceAttr(addr, "options.1.disabled", "true"),
					resource.TestCheckResourceAttrSet(addr, "option_ids.S"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.scoped", "context_id", scopedID),
					resource.TestCheckTypeSetElemAttr("data.atlassian_jira_custom_field_context.scoped", "project_ids.*", "10001"),
					resource.TestCheckTypeSetElemAttr("data.atlassian_jira_custom_field_context.scoped", "issue_type_ids.*", "10000"),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.global", "context_id", defaultID),
					resource.TestCheckResourceAttr("data.atlassian_jira_custom_field_context.global", "name", "Default field context for Size"),
				),
			},
		},
	})
}

// TestAccCustomFieldContextDataSource_lookupErrors fails when a name matches more than
// one context, which Jira allows, and when the lookup sets neither or both of name and
// global.
func TestAccCustomFieldContextDataSource_lookupErrors(t *testing.T) {
	fake := useFakeContexts(t)
	fake.AddField(testContextFieldID, "Size")
	fake.AddContext(testContextFieldID, "Size: teams", []string{"10001"}, nil)
	fake.AddContext(testContextFieldID, "Size: teams", []string{"10002"}, nil)

	lookup := func(arguments string) string {
		return fmt.Sprintf(`
data "atlassian_jira_custom_field_context" "t" {
  field_id = %q
  %s
}
`, testContextFieldID, arguments)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      lookup(`name = "Size: teams"`),
				ExpectError: regexp.MustCompile(`More than one custom field context found`),
			},
			{
				Config:      lookup(``),
				ExpectError: regexp.MustCompile(`Invalid custom field context lookup`),
			},
			{
				Config:      lookup("name = \"Size: teams\"\n  global = true"),
				ExpectError: regexp.MustCompile(`Invalid custom field context lookup`),
			},
		},
	})
}

// TestAccCustomFieldContextOptionsResource_refusesUnlisted fails to create the resource
// on a context that already has an option the configuration leaves out, because the
// plan would not show its deletion. After an import, the plan shows it and the apply
// deletes it.
func TestAccCustomFieldContextOptionsResource_refusesUnlisted(t *testing.T) {
	fake := useFakeContexts(t)
	contextID := fake.AddField(testContextFieldID, "Size")
	fake.SetOptions(contextID, jira.FakeFieldOption{Value: "S"}, jira.FakeFieldOption{Value: "M"})

	const addr = "atlassian_jira_custom_field_context_options.t"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccCustomFieldContextOptionsConfig(contextID, `[{ value = "S" }]`),
				ExpectError: regexp.MustCompile(`Context has options the configuration does not list`),
			},
			{
				PreConfig: func() {
					if got := fake.OptionValues(contextID); !slices.Equal(got, []string{"S", "M"}) {
						t.Fatalf("options after the refused create = %q, want both kept", got)
					}
				},
				Config: fmt.Sprintf(`
import {
  to = atlassian_jira_custom_field_context_options.t
  id = "%s/%s"
}
`, testContextFieldID, contextID) + testAccCustomFieldContextOptionsConfig(contextID, `[{ value = "S" }]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: testAccCheckFakeOptions(fake, contextID, "S"),
			},
		},
	})
}

// TestAccCustomFieldContextOptionsResource_moveRefusesUnlisted fails to move the options
// to another context that already has an option the configuration leaves out, before
// it deletes anything from the first context.
func TestAccCustomFieldContextOptionsResource_moveRefusesUnlisted(t *testing.T) {
	fake := useFakeContexts(t)
	defaultID := fake.AddField(testContextFieldID, "Size")
	otherID := fake.AddContext(testContextFieldID, "Size: DEV", []string{"10001"}, nil)
	fake.SetOptions(otherID, jira.FakeFieldOption{Value: "XL"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccCustomFieldContextOptionsConfig(defaultID, `[{ value = "S" }]`),
			},
			{
				Config:      testAccCustomFieldContextOptionsConfig(otherID, `[{ value = "S" }]`),
				ExpectError: regexp.MustCompile(`Context has options the configuration does not list`),
			},
			{
				PreConfig: func() {
					if got := fake.OptionValues(defaultID); !slices.Equal(got, []string{"S"}) {
						t.Fatalf("options of the first context = %q, want them kept", got)
					}
					if got := fake.OptionValues(otherID); !slices.Equal(got, []string{"XL"}) {
						t.Fatalf("options of the other context = %q, want them kept", got)
					}
				},
				Config:   testAccCustomFieldContextOptionsConfig(defaultID, `[{ value = "S" }]`),
				PlanOnly: true,
			},
		},
	})
}

func testAccCheckFakeOptions(fake *jira.FakeCustomFieldContexts, contextID string, want ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := fake.OptionValues(contextID); !slices.Equal(got, want) {
			return fmt.Errorf("options = %q, want %q", got, want)
		}
		return nil
	}
}
