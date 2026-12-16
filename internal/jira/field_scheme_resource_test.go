package jira_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const fieldSchemeAddr = "atlassian_jira_field_scheme.t"

// The fields Jira keeps in every scheme of the fake catalog, besides the hidden
// dataclassification.
var fakeLockedFields = []string{"customfield_10000", "customfield_10011", "issuetype", "summary"}

func useFakeFieldSchemes(t *testing.T) *jira.FakeFieldSchemes {
	t.Helper()
	fake := jira.NewFakeFieldSchemes(t, jira.DefaultFakeFieldCatalog())
	setMockAtlassianEnv(t, fake.URL())
	return fake
}

// checkFakeSchemesGone checks that only Jira's default scheme is left.
func checkFakeSchemesGone(fake *jira.FakeFieldSchemes) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := fake.SchemeIDs(); !slices.Equal(got, []string{"1"}) {
			return fmt.Errorf("schemes after destroy = %v, want only the default", got)
		}
		return nil
	}
}

func schemeIDFromState(s *terraform.State) (string, error) {
	rs, ok := s.RootModule().Resources[fieldSchemeAddr]
	if !ok {
		return "", fmt.Errorf("%s not in state", fieldSchemeAddr)
	}
	return rs.Primary.ID, nil
}

// checkFakeField compares a scheme field in the fake with Jira's JSON for it.
func checkFakeField(fake *jira.FakeFieldSchemes, fieldID, want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := schemeIDFromState(s)
		if err != nil {
			return err
		}
		if got := fake.FieldJSON(id, fieldID); got != want {
			return fmt.Errorf("field %s in Jira =\n%s\nwant\n%s", fieldID, got, want)
		}
		return nil
	}
}

func checkFakeFieldIDs(fake *jira.FakeFieldSchemes, want ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := schemeIDFromState(s)
		if err != nil {
			return err
		}
		want = append(want, fakeLockedFields...)
		want = append(want, "dataclassification")
		slices.Sort(want)
		if got := fake.FieldIDs(id); !slices.Equal(got, want) {
			return fmt.Errorf("fields in Jira = %v, want %v", got, want)
		}
		return nil
	}
}

const fieldSchemeCreateConfig = `
resource "atlassian_jira_field_scheme" "t" {
  name        = "Flow fields"
  description = "Fields for the flow"
  fields = {
    reporter = { required = true }
    labels = {
      available_on = ["10001", "10002"]
      work_type_overrides = {
        "10001" = { required = true }
      }
    }
    customfield_10100 = {
      renderer_type = "atlassian-wiki-renderer"
      work_type_overrides = {
        "10003" = { description = "Bug only" }
      }
    }
  }
}
`

const fieldSchemeUpdateConfig = `
resource "atlassian_jira_field_scheme" "t" {
  name = "Flow fields v2"
  fields = {
    summary  = { required = true, description = "One line" }
    reporter = { required = true }
    duedate  = { required = true }
    labels = {
      work_type_overrides = {
        "10002" = { description = "Task labels" }
      }
    }
  }
}
`

func TestAccFieldSchemeResource_lifecycle(t *testing.T) {
	fake := useFakeFieldSchemes(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: fieldSchemeCreateConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(fieldSchemeAddr, "id"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "description", "Fields for the flow"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.%", "3"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.reporter.required", "true"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.reporter.description", ""),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.reporter.renderer_type", jira.FakeTextRenderer),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.labels.required", "false"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.labels.work_type_overrides.10001.required", "true"),
					checkFakeFieldIDs(fake, "customfield_10100", "labels", "reporter"),
					checkFakeField(fake, "labels", `{"fieldId":"labels","restrictedToWorkTypes":["10001","10002"],"workTypeParameters":[`+
						`{"isRequired":true,"rendererType":"jira-text-renderer","workTypeId":"10001"},`+
						`{"isRequired":false,"rendererType":"jira-text-renderer","workTypeId":"10002"}]}`),
					checkFakeField(fake, "customfield_10100", `{"fieldId":"customfield_10100","parameters":{"isRequired":false,`+
						`"rendererType":"atlassian-wiki-renderer"},"workTypeParameters":[{"description":"Bug only","workTypeId":"10003"}]}`),
				),
			},
			{
				Config: fieldSchemeUpdateConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fieldSchemeAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(fieldSchemeAddr, "name", "Flow fields v2"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "description", ""),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.%", "4"),
					resource.TestCheckNoResourceAttr(fieldSchemeAddr, "fields.labels.available_on"),
					checkFakeFieldIDs(fake, "duedate", "labels", "reporter"),
					checkFakeField(fake, "summary", `{"fieldId":"summary","parameters":{"description":"One line",`+
						`"isRequired":true,"rendererType":"jira-text-renderer"}}`),
					// Jira keeps the Story entry it made when the field was limited. Its
					// renderer type equals the default, so it changes nothing.
					checkFakeField(fake, "labels", `{"fieldId":"labels","parameters":{"isRequired":false,`+
						`"rendererType":"jira-text-renderer"},"workTypeParameters":[{"rendererType":"jira-text-renderer","workTypeId":"10001"},`+
						`{"description":"Task labels","workTypeId":"10002"}]}`),
				),
			},
			{
				// An import reads every field, the locked ones too.
				ResourceName:      fieldSchemeAddr,
				ImportState:       true,
				ImportStateVerify: false,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d states, want 1", len(states))
					}
					a := states[0].Attributes
					want := map[string]string{
						"name":                      "Flow fields v2",
						"fields.%":                  "7",
						"fields.summary.required":   "true",
						"fields.issuetype.required": "true",
						"fields.customfield_10011.available_on.0":             "10000",
						"fields.customfield_10011.description":                "Provide a short name to identify this epic.",
						"fields.labels.work_type_overrides.10002.description": "Task labels",
					}
					for k, v := range want {
						if a[k] != v {
							return fmt.Errorf("imported %s = %q, want %q", k, a[k], v)
						}
					}
					if _, ok := a["fields.dataclassification.required"]; ok {
						return fmt.Errorf("imported the hidden field dataclassification")
					}
					return nil
				},
			},
		},
	})
}

// A scheme made in Jira imports with a configuration that lists all of its fields
// and plans no change, so a hand-made scheme can be brought under management.
func TestAccFieldSchemeResource_importWithoutChanges(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	id := fake.CreateScheme("Copied in Jira")
	fake.EditField(id, "labels", func(restrictedTo *[]string, params *jira.FakeFieldParams, workTypes map[string]jira.FakeFieldParams) {
		*restrictedTo = []string{"10001", "10000"}
		*params = jira.FakeFieldParams{}
		r := jira.FakeTextRenderer
		yes, no := true, false
		workTypes["10001"] = jira.FakeFieldParams{Required: &yes, Renderer: &r}
		workTypes["10000"] = jira.FakeFieldParams{Required: &no, Renderer: &r}
	})

	config := fmt.Sprintf(`
import {
  to = atlassian_jira_field_scheme.t
  id = %q
}

resource "atlassian_jira_field_scheme" "t" {
  name = "Copied in Jira"
  fields = {
    summary           = { required = true }
    issuetype         = { required = true }
    customfield_10000 = {}
    customfield_10011 = {
      available_on = ["10000"]
      description  = "Provide a short name to identify this epic."
    }
    reporter    = { required = true }
    description = {}
    environment = { description = "For example operating system." }
    labels = {
      available_on = ["10000", "10001"]
      work_type_overrides = {
        "10001" = { required = true }
      }
    }
  }
}
`, id)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fieldSchemeAddr, plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.description.renderer_type", jira.FakeWikiRenderer),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.%", "8"),
				),
			},
		},
	})
}

// After an import, a configuration without the fields Jira keeps in every scheme
// drops them from the state and changes nothing in Jira. A kept field that leaves
// the configuration stays in Jira with its last settings.
func TestAccFieldSchemeResource_keptFieldsLeaveState(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	id := fake.CreateScheme("Kept fields")

	fieldsConfig := func(extra string) string {
		return fmt.Sprintf(`
import {
  to = atlassian_jira_field_scheme.t
  id = %q
}

resource "atlassian_jira_field_scheme" "t" {
  name = "Kept fields"
  fields = {
    reporter    = { required = true }
    labels      = {}
    description = {}
    environment = { description = "For example operating system." }
    %s
  }
}
`, id, extra)
	}
	checkNoWrites := func(_ *terraform.State) error {
		if w := fake.Writes(); len(w) > 0 {
			return fmt.Errorf("writes to Jira = %v, want none", w)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: fieldsConfig(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fieldSchemeAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.%", "4"),
					checkNoWrites,
					checkFakeFieldIDs(fake, "description", "environment", "labels", "reporter"),
				),
			},
			{
				Config: fieldsConfig(`summary = { required = true, description = "Short title" }`),
				Check: checkFakeField(fake, "summary", `{"fieldId":"summary","parameters":{"description":"Short title",`+
					`"isRequired":true,"rendererType":"jira-text-renderer"}}`),
			},
			{
				Config: fieldsConfig(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.%", "4"),
					checkFakeField(fake, "summary", `{"fieldId":"summary","parameters":{"description":"Short title",`+
						`"isRequired":true,"rendererType":"jira-text-renderer"}}`),
				),
			},
		},
	})
}

// Changes made in Jira show as an update that puts the scheme back. Fields Jira
// keeps in every scheme are left alone when the configuration does not list them.
func TestAccFieldSchemeResource_drift(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	var schemeID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: fieldSchemeCreateConfig,
				Check: func(s *terraform.State) error {
					var err error
					schemeID, err = schemeIDFromState(s)
					return err
				},
			},
			{
				PreConfig: func() {
					yes := true
					edited := "Edited in Jira"
					fake.EditField(schemeID, "labels", func(_ *[]string, _ *jira.FakeFieldParams, workTypes map[string]jira.FakeFieldParams) {
						p := workTypes["10002"]
						p.Required = &yes
						workTypes["10002"] = p
					})
					fake.EditField(schemeID, "duedate", func(*[]string, *jira.FakeFieldParams, map[string]jira.FakeFieldParams) {})
					fake.EditField(schemeID, "summary", func(_ *[]string, params *jira.FakeFieldParams, _ map[string]jira.FakeFieldParams) {
						params.Description = &edited
					})
				},
				Config: fieldSchemeCreateConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(fieldSchemeAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkFakeFieldIDs(fake, "customfield_10100", "labels", "reporter"),
					checkFakeField(fake, "labels", `{"fieldId":"labels","restrictedToWorkTypes":["10001","10002"],"workTypeParameters":[`+
						`{"isRequired":true,"rendererType":"jira-text-renderer","workTypeId":"10001"},`+
						`{"isRequired":false,"rendererType":"jira-text-renderer","workTypeId":"10002"}]}`),
					checkFakeField(fake, "summary", `{"fieldId":"summary","parameters":{"description":"Edited in Jira",`+
						`"isRequired":true,"rendererType":"jira-text-renderer"}}`),
				),
			},
			{
				// A scheme deleted in Jira is planned again.
				PreConfig:          func() { fake.DeleteScheme(schemeID) },
				Config:             fieldSchemeCreateConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccFieldSchemeResource_invalidOverrides(t *testing.T) {
	useFakeFieldSchemes(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_field_scheme" "t" {
  name = "Bad"
  fields = {
    labels = {
      available_on        = ["10001"]
      work_type_overrides = { "10002" = { required = true } }
    }
  }
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`not available on work type 10002`),
			},
			{
				Config: `
resource "atlassian_jira_field_scheme" "t" {
  name = "Bad"
  fields = {
    labels = {
      work_type_overrides = { "10002" = {} }
    }
  }
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`sets nothing`),
			},
			{
				Config: `
resource "atlassian_jira_field_scheme" "t" {
  name   = "Bad"
  fields = { labels = { available_on = ["Story"] } }
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`must be a work type`),
			},
		},
	})
}

// A field or an override known only at apply passes validation and applies.
func TestAccFieldSchemeResource_valuesKnownAtApply(t *testing.T) {
	fake := useFakeFieldSchemes(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: `
resource "terraform_data" "reporter" {
  input = { required = true }
}

resource "terraform_data" "story" {
  input = { description = "Story labels" }
}

resource "atlassian_jira_field_scheme" "t" {
  name = "Known later"
  fields = {
    reporter = terraform_data.reporter.output
    labels = {
      available_on        = ["10001"]
      work_type_overrides = { "10001" = terraform_data.story.output }
    }
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.reporter.required", "true"),
					resource.TestCheckResourceAttr(fieldSchemeAddr, "fields.labels.work_type_overrides.10001.description", "Story labels"),
					checkFakeFieldIDs(fake, "labels", "reporter"),
				),
			},
		},
	})
}

// When the read after an apply fails, the apply reports Jira's error and the state
// still records the scheme, so destroy finds it.
func TestAccFieldSchemeResource_readFailsAfterApply(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	fake.FailFieldReadsAfterParameterWrite()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_field_scheme" "t" {
  name = "Read fails"
  fields = {
    reporter = { required = true }
    duedate  = { required = true }
  }
}
`,
				ExpectError: regexp.MustCompile(`Field read failed`),
			},
		},
	})
}

// A setting Jira locks fails the apply with Jira's message.
func TestAccFieldSchemeResource_lockedSetting(t *testing.T) {
	fake := useFakeFieldSchemes(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_field_scheme" "t" {
  name   = "Locked"
  fields = { summary = {} }
}
`,
				ExpectError: regexp.MustCompile(`Field summary\s+cannot have required\s+changed`),
			},
		},
	})
}

// Jira refuses to delete a scheme a project uses; the error says what to do.
func TestAccFieldSchemeResource_deleteInUse(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	fake.AddProject("10400")
	config := `
resource "atlassian_jira_field_scheme" "t" {
  name   = "In use"
  fields = {}
}
`
	var schemeID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeSchemesGone(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkFakeFieldIDs(fake),
					func(s *terraform.State) error {
						var err error
						schemeID, err = schemeIDFromState(s)
						return err
					},
				),
			},
			{
				PreConfig:   func() { fake.SetProjectScheme("10400", schemeID) },
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Assign those\s+projects another field scheme first`),
			},
			{
				PreConfig: func() { fake.SetProjectScheme("10400", "1") },
				Config:    config,
			},
		},
	})
}
