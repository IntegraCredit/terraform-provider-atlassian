package jira_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const automationRuleAddr = "atlassian_jira_automation_rule.t"

const fakeProjectARIPrefix = "ari:cloud:jira:" + jira.FakeAutomationCloudID + ":project/"

func useFakeAutomation(t *testing.T) *jira.FakeAutomation {
	t.Helper()
	fake := jira.NewFakeAutomation(t)
	setMockAtlassianEnv(t, fake.URL())
	t.Setenv("ATLASSIAN_API_GATEWAY_URL", fake.URL())
	return fake
}

// automationRuleConfig returns a rule that comments on new issues, with the
// scope and other attributes in extra.
func automationRuleConfig(name, extra string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_automation_rule" "t" {
  rule = jsonencode({
    name                = %q
    authorAccountId     = "712020:fake-author"
    actor               = { type = "ACCOUNT_ID", actor = "557058:f58131cb-b67d-43c7-b30d-6b58d40bd077" }
    canOtherRuleTrigger = false
    notifyOnError       = "FIRSTERROR"
    writeAccessType     = "UNRESTRICTED"
    trigger = {
      component = "TRIGGER"
      type      = "jira.issue.event.trigger:created"
      value = {
        eventKey     = "jira:issue_created"
        issueEvent   = "issue_created"
        eventFilters = []
      }
    }
    components = [{
      component = "ACTION"
      type      = "jira.issue.comment"
      value     = { comment = "Thanks for the report.", publicComment = true }
    }]
  })
%s
}
`, name, extra)
}

// fakeRuleUUID returns the UUID of the only rule of the fake.
func fakeRuleUUID(t *testing.T, fake *jira.FakeAutomation) string {
	t.Helper()
	uuids := fake.UUIDs()
	if len(uuids) != 1 {
		t.Fatalf("fake has rules %v, want one", uuids)
	}
	return uuids[0]
}

// checkFakeCalls checks the writes the fake served since its last reset, with
// the rule's UUID written as {uuid}.
func checkFakeCalls(fake *jira.FakeAutomation, want ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		uuid := s.RootModule().Resources[automationRuleAddr].Primary.ID
		got := fake.Calls()
		for i := range got {
			got[i] = strings.ReplaceAll(got[i], uuid, "{uuid}")
		}
		if !slices.Equal(got, want) {
			return fmt.Errorf("writes = %q, want %q", got, want)
		}
		return nil
	}
}

// checkFakeRule checks a key of the rule stored in the fake.
func checkFakeRule(fake *jira.FakeAutomation, key string, want any) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		uuid := s.RootModule().Resources[automationRuleAddr].Primary.ID
		rule := fake.Rule(uuid)
		if rule == nil {
			return fmt.Errorf("fake has no rule %s", uuid)
		}
		got, _ := json.Marshal(rule[key])
		wantJSON, _ := json.Marshal(want)
		if string(got) != string(wantJSON) {
			return fmt.Errorf("rule %s = %s, want %s", key, got, wantJSON)
		}
		return nil
	}
}

func checkFakeAutomationEmpty(fake *jira.FakeAutomation) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if uuids := fake.UUIDs(); len(uuids) != 0 {
			return fmt.Errorf("rules left after destroy: %v", uuids)
		}
		return nil
	}
}

// The rule is created with its scope and state in one request. Each later
// change sends only the request it needs: the rule, its scope or its state.
// Destroy disables the rule, then deletes it.
func TestAccAutomationRuleResource_lifecycle(t *testing.T) {
	fake := useFakeAutomation(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if got, want := fake.Calls(), []string{"PUT /rule/{uuid}/state", "DELETE /rule/{uuid}"}; len(got) != 2 ||
				!strings.HasSuffix(got[0], "/state") || !strings.HasPrefix(got[1], "DELETE ") {
				return fmt.Errorf("destroy writes = %q, want %q", got, want)
			}
			return checkFakeAutomationEmpty(fake)(s)
		},
		Steps: []resource.TestStep{
			{
				Config: automationRuleConfig("Comment on new issues", `  project_ids = ["10000", "10001"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(automationRuleAddr, "id"),
					resource.TestCheckResourceAttr(automationRuleAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(automationRuleAddr, "global", "false"),
					resource.TestCheckTypeSetElemAttr(automationRuleAddr, "project_ids.*", "10000"),
					resource.TestCheckTypeSetElemAttr(automationRuleAddr, "project_ids.*", "10001"),
					resource.TestCheckNoResourceAttr(automationRuleAddr, "project_type"),
					checkFakeCalls(fake, "POST /rule"),
					checkFakeRule(fake, "state", "ENABLED"),
					checkFakeRule(fake, "ruleScopeARIs", []string{fakeProjectARIPrefix + "10000", fakeProjectARIPrefix + "10001"}),
				),
			},
			{
				ResourceName:            automationRuleAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rule"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					rule := states[0].Attributes["rule"]
					for _, want := range []string{`"name":"Comment on new issues"`, `"type":"jira.issue.comment"`, `"schemaVersion":2`} {
						if !strings.Contains(rule, want) {
							return fmt.Errorf("imported rule %s lacks %s", rule, want)
						}
					}
					for _, gone := range []string{`"uuid"`, `"state"`, `"ruleScopeARIs"`, `"created"`, `"updated"`} {
						if strings.Contains(rule, gone) {
							return fmt.Errorf("imported rule %s has %s", rule, gone)
						}
					}
					return nil
				},
			},
			{
				PreConfig: fake.ResetCalls,
				Config:    automationRuleConfig("Comment on every new issue", `  project_ids = ["10000", "10001"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(automationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkFakeCalls(fake, "PUT /rule/{uuid}"),
					checkFakeRule(fake, "name", "Comment on every new issue"),
					checkFakeRule(fake, "state", "ENABLED"),
				),
			},
			{
				PreConfig: fake.ResetCalls,
				Config: automationRuleConfig("Comment on every new issue", `  project_ids = ["10000", "10001"]
  enabled     = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(automationRuleAddr, "enabled", "false"),
					checkFakeCalls(fake, "PUT /rule/{uuid}/state"),
					checkFakeRule(fake, "state", "DISABLED"),
				),
			},
			{
				PreConfig: fake.ResetCalls,
				Config: automationRuleConfig("Comment on every new issue", `  global  = true
  enabled = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(automationRuleAddr, "global", "true"),
					resource.TestCheckNoResourceAttr(automationRuleAddr, "project_ids"),
					checkFakeCalls(fake, "PUT /rule/{uuid}/rule-scope"),
					checkFakeRule(fake, "ruleScopeARIs", []string{"ari:cloud:jira::site/" + jira.FakeAutomationCloudID}),
				),
			},
			{
				PreConfig: fake.ResetCalls,
				Config:    automationRuleConfig("Comment on every new issue", `  project_type = "jira-software"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(automationRuleAddr, "global", "false"),
					resource.TestCheckResourceAttr(automationRuleAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(automationRuleAddr, "project_type", "jira-software"),
					checkFakeCalls(fake, "PUT /rule/{uuid}/rule-scope", "PUT /rule/{uuid}/state"),
					checkFakeRule(fake, "ruleScopeARIs", []string{"ari:cloud:jira-software::site/" + jira.FakeAutomationCloudID}),
					checkFakeRule(fake, "state", "ENABLED"),
				),
			},
			{
				// A rule update sets the state and scope too, in one request.
				PreConfig: fake.ResetCalls,
				Config: automationRuleConfig("Comment on new issues", `  project_ids = ["10002"]
  enabled     = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkFakeCalls(fake, "PUT /rule/{uuid}"),
					checkFakeRule(fake, "name", "Comment on new issues"),
					checkFakeRule(fake, "state", "DISABLED"),
					checkFakeRule(fake, "ruleScopeARIs", []string{fakeProjectARIPrefix + "10002"}),
				),
			},
			{
				// Reset the calls before destroy, which CheckDestroy checks.
				PreConfig: fake.ResetCalls,
				Config: automationRuleConfig("Comment on new issues", `  project_ids = ["10002"]
  enabled     = false`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// Changes made in Jira show in the plan when the configuration sets the
// changed key. A rule deleted in Jira is created again.
func TestAccAutomationRuleResource_drift(t *testing.T) {
	fake := useFakeAutomation(t)
	config := automationRuleConfig("Drift rule", `  project_ids = ["10000"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeAutomationEmpty(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					fake.Edit(fakeRuleUUID(t, fake), func(rule map[string]any) { rule["name"] = "Renamed in Jira" })
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(automationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: checkFakeRule(fake, "name", "Drift rule"),
			},
			{
				PreConfig: func() {
					fake.Edit(fakeRuleUUID(t, fake), func(rule map[string]any) {
						rule["components"].([]any)[0].(map[string]any)["value"].(map[string]any)["comment"] = "Edited"
					})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(automationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				PreConfig: func() {
					fake.Edit(fakeRuleUUID(t, fake), func(rule map[string]any) {
						rule["state"] = "DISABLED"
						rule["ruleScopeARIs"] = []any{fakeProjectARIPrefix + "10002"}
					})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(automationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkFakeRule(fake, "state", "ENABLED"),
					checkFakeRule(fake, "ruleScopeARIs", []string{fakeProjectARIPrefix + "10000"}),
				),
			},
			{
				// A key the configuration does not set is Jira's to change.
				PreConfig: func() {
					fake.Edit(fakeRuleUUID(t, fake), func(rule map[string]any) { rule["description"] = "Edited in Jira" })
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() { fake.Remove(fakeRuleUUID(t, fake)) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(automationRuleAddr, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// Keys Jira adds, empty values Jira leaves out and JSON written by hand do not
// show as changes after apply.
func TestAccAutomationRuleResource_normalization(t *testing.T) {
	fake := useFakeAutomation(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             checkFakeAutomationEmpty(fake),
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_automation_rule" "t" {
  rule = <<-EOT
    {
      "name": "Hand written",
      "description": "",
      "labels": [],
      "authorAccountId": "712020:fake-author",
      "actor": {"type": "EVENT_INITIATOR"},
      "canOtherRuleTrigger": null,
      "notifyOnError": "NEVER",
      "writeAccessType": "OWNER_ONLY",
      "trigger": {
        "component": "TRIGGER",
        "type": "jira.manual.trigger.issue",
        "schemaVersion": 1,
        "value": {"groups": []},
        "conditions": []
      },
      "components": [
        {
          "component": "ACTION",
          "type": "jira.issue.comment",
          "value": {"comment": "Done."},
          "connectionId": null
        }
      ]
    }
  EOT
  global = true
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(automationRuleAddr, "global", "true"),
					checkFakeRule(fake, "canOtherRuleTrigger", false),
					func(s *terraform.State) error {
						rule := fake.Rule(s.RootModule().Resources[automationRuleAddr].Primary.ID)
						trigger := rule["trigger"].(map[string]any)
						comment := rule["components"].([]any)[0].(map[string]any)
						if trigger["schemaVersion"] != 3 || comment["schemaVersion"] != 2 {
							return fmt.Errorf("schema versions = %v, %v; want Jira's 3, 2", trigger["schemaVersion"], comment["schemaVersion"])
						}
						if comment["value"].(map[string]any)["sendNotifications"] != true {
							return fmt.Errorf("comment value lacks Jira's defaults: %v", comment["value"])
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccAutomationRuleResource_invalidConfig(t *testing.T) {
	useFakeAutomation(t)

	cases := map[string]struct {
		config string
		err    string
	}{
		"not JSON": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule   = "{not json"
  global = true
}`,
			err: `rule must be a JSON object`,
		},
		"array": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule   = "[]"
  global = true
}`,
			err: `rule must be a JSON object`,
		},
		"state in rule": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule   = jsonencode({ name = "x", state = "ENABLED", created = 1 })
  global = true
}`,
			err: `(?s)Remove "state" from rule: set it with enabled.*Remove "created" from rule`,
		},
		"no scope": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule = jsonencode({ name = "x" })
}`,
			err: `Set exactly one of global = true, project_ids or project_type`,
		},
		"two scopes": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule        = jsonencode({ name = "x" })
  global      = true
  project_ids = ["10000"]
}`,
			err: `Set exactly one of global = true, project_ids or project_type`,
		},
		"project type": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule         = jsonencode({ name = "x" })
  project_type = "software"
}`,
			err: `must be a project type such as jira-software`,
		},
		"project key": {
			config: `
resource "atlassian_jira_automation_rule" "t" {
  rule        = jsonencode({ name = "x" })
  project_ids = ["DEV"]
}`,
			err: `must be a numeric project ID`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      tc.config,
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(tc.err),
					},
				},
			})
		})
	}
}

// A rule scoped to something the resource cannot show, such as a Jira Service
// Management team, cannot be imported.
func TestAccAutomationRuleResource_unsupportedScope(t *testing.T) {
	fake := useFakeAutomation(t)
	uuid := fake.Add(map[string]any{
		"name":          "Team rule",
		"state":         "ENABLED",
		"trigger":       map[string]any{"component": "TRIGGER", "type": "jira.manual.trigger.issue"},
		"ruleScopeARIs": []any{"ari:cloud:jira-servicedesk:" + jira.FakeAutomationCloudID + ":operation-team/42"},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        automationRuleConfig("Team rule", `  global = true`),
				ResourceName:  automationRuleAddr,
				ImportState:   true,
				ImportStateId: uuid,
				ExpectError:   regexp.MustCompile(`is not a project, a project type or the whole site`),
			},
		},
	})
}

// Jira says only that it cannot parse a rule that lacks a key it needs, so
// the error lists the keys.
func TestAccAutomationRuleResource_missingKeyHint(t *testing.T) {
	fake := useFakeAutomation(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "atlassian_jira_automation_rule" "t" {
  rule = jsonencode({
    name    = "No actor"
    trigger = { component = "TRIGGER", type = "jira.manual.trigger.issue" }
    components = [{ component = "ACTION", type = "jira.issue.comment", value = { comment = "x" } }]
  })
  global = true
}`,
				ExpectError: regexp.MustCompile(`(?s)could not be parsed.*Jira cannot parse a rule without these keys: name, actor, authorAccountId`),
			},
		},
	})
	if uuids := fake.UUIDs(); len(uuids) != 0 {
		t.Errorf("rules created: %v", uuids)
	}
}

func TestAccAutomationRuleDataSource(t *testing.T) {
	fake := useFakeAutomation(t)
	for i := range 3 {
		fake.Add(map[string]any{
			"name":          fmt.Sprintf("Other rule %d", i),
			"state":         "DISABLED",
			"trigger":       map[string]any{"component": "TRIGGER", "type": "jira.manual.trigger.issue"},
			"ruleScopeARIs": []any{"ari:cloud:jira::site/" + jira.FakeAutomationCloudID},
		})
	}

	config := automationRuleConfig("Looked up", `  project_ids = ["10000"]`) + `
data "atlassian_jira_automation_rule" "by_name" {
  name = jsondecode(atlassian_jira_automation_rule.t.rule).name
}

data "atlassian_jira_automation_rule" "by_id" {
  id = atlassian_jira_automation_rule.t.id
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.atlassian_jira_automation_rule.by_name", "id", automationRuleAddr, "id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_automation_rule.by_name", "enabled", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_automation_rule.by_name", "global", "false"),
					resource.TestCheckTypeSetElemAttr("data.atlassian_jira_automation_rule.by_name", "project_ids.*", "10000"),
					resource.TestCheckResourceAttr("data.atlassian_jira_automation_rule.by_id", "name", "Looked up"),
					resource.TestMatchResourceAttr("data.atlassian_jira_automation_rule.by_id", "rule", regexp.MustCompile(`"type":"jira.issue.comment"`)),
				),
			},
		},
	})
}

func TestAccAutomationRuleDataSource_errors(t *testing.T) {
	fake := useFakeAutomation(t)
	for range 2 {
		fake.Add(map[string]any{
			"name":          "Twin",
			"state":         "ENABLED",
			"trigger":       map[string]any{"component": "TRIGGER", "type": "jira.manual.trigger.issue"},
			"ruleScopeARIs": []any{"ari:cloud:jira::site/" + jira.FakeAutomationCloudID},
		})
	}

	cases := map[string]struct {
		config string
		err    string
	}{
		"two matches": {config: `data "atlassian_jira_automation_rule" "t" { name = "Twin" }`, err: `2 automation rules are named "Twin"`},
		"no match":    {config: `data "atlassian_jira_automation_rule" "t" { name = "Nobody" }`, err: `no automation rule is named "Nobody"`},
		"unknown id":  {config: `data "atlassian_jira_automation_rule" "t" { id = "019b3a5c-0000-7000-8000-999999999999" }`, err: `No automation rule has UUID`},
		"neither":     {config: `data "atlassian_jira_automation_rule" "t" {}`, err: `Set exactly one of id or name`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: tc.config, ExpectError: regexp.MustCompile(tc.err)}},
			})
		})
	}
}
