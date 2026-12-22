package jira_test

import (
	"context"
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

const integrationRuleAddr = "atlassian_jira_automation_rule.test"

// automationForJiraAccountID is the account of the Automation for Jira app,
// the usual actor of a rule.
const automationForJiraAccountID = "557058:f58131cb-b67d-43c7-b30d-6b58d40bd077"

func init() {
	resource.AddTestSweepers("atlassian_jira_automation_rule", &resource.Sweeper{
		Name: "atlassian_jira_automation_rule",
		F:    sweepAutomationRules,
	})
}

// sweepAutomationRules disables and deletes the rules whose names start with
// tf-acc-test-.
func sweepAutomationRules(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()

	automation, err := client.Automation(ctx)
	if err != nil {
		return fmt.Errorf("reaching the automation rule API for sweep: %w", err)
	}

	var page struct {
		Links struct {
			Next *string `json:"next"`
		} `json:"links"`
		Data []struct {
			UUID string `json:"uuid"`
			Name string `json:"name"`
		} `json:"data"`
	}
	var uuids []string
	path := "/rule/summary?limit=100"
	for {
		page.Links.Next = nil
		page.Data = nil
		if err := automation.Get(ctx, path, &page); err != nil {
			return fmt.Errorf("listing automation rules for sweep: %w", err)
		}
		for _, rule := range page.Data {
			if strings.HasPrefix(rule.Name, "tf-acc-test-") {
				uuids = append(uuids, rule.UUID)
			}
		}
		if page.Links.Next == nil || *page.Links.Next == "" || len(page.Data) == 0 {
			break
		}
		path = "/rule/summary" + *page.Links.Next
	}

	for _, uuid := range uuids {
		if err := disableAndDeleteRule(ctx, automation, uuid); err != nil {
			fmt.Printf("[WARN] Failed to delete automation rule %s: %s\n", uuid, err)
		}
	}
	return nil
}

// disableAndDeleteRule deletes a rule as Jira allows: disabled first.
func disableAndDeleteRule(ctx context.Context, automation *atlassian.Client, uuid string) error {
	rulePath := "/rule/" + atlassian.PathEscape(uuid)
	if err := automation.Put(ctx, rulePath+"/state", map[string]string{"value": "DISABLED"}, nil); err != nil {
		return fmt.Errorf("disabling: %w", err)
	}
	if _, err := automation.DeleteWithStatus(ctx, rulePath); err != nil {
		return fmt.Errorf("deleting: %w", err)
	}
	return nil
}

func testCheckAutomationRuleDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	ctx := context.Background()
	automation, err := client.Automation(ctx)
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_automation_rule" {
			continue
		}
		var rule map[string]any
		status, err := automation.GetWithStatus(ctx, "/rule/"+atlassian.PathEscape(rs.Primary.ID), &rule)
		if status != http.StatusNotFound {
			return fmt.Errorf("automation rule %s still exists (status %d, %v)", rs.Primary.ID, status, err)
		}
	}
	return nil
}

// testIntegrationAutomationRuleConfig is a project and a rule that comments on
// the project's new issues. scope sets the rule's scope and enabled state.
func testIntegrationAutomationRuleConfig(projectKey, name, authorAccountID, comment, scope string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_project" "test" {
  key              = %[1]q
  name             = %[2]q
  project_type_key = "software"
  lead_account_id  = %[3]q
}

resource "atlassian_jira_automation_rule" "test" {
  rule = jsonencode({
    name                = %[2]q
    description         = "Integration test rule (run %[4]s)"
    authorAccountId     = %[3]q
    actor               = { type = "ACCOUNT_ID", actor = %[5]q }
    canOtherRuleTrigger = false
    notifyOnError       = "FIRSTERROR"
    writeAccessType     = "UNRESTRICTED"
    labels              = []
    trigger = {
      component = "TRIGGER"
      type      = "jira.issue.event.trigger:created"
      value = {
        eventKey   = "jira:issue_created"
        issueEvent = "issue_created"
      }
    }
    components = [{
      component = "ACTION"
      type      = "jira.issue.comment"
      value     = { comment = %[6]q, publicComment = true }
    }]
  })
%[7]s
}
`, projectKey, name, authorAccountID, testutil.RunID(), automationForJiraAccountID, comment, scope)
}

// TestIntegrationAutomationRuleResource_lifecycle creates a project-scoped
// rule, imports it, changes its content, state and scope in place, and
// destroys it, which disables and deletes it.
func TestIntegrationAutomationRuleResource_lifecycle(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	projectKey := "TFACC" + acctest.RandStringFromCharSet(4, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	rName := acctest.RandomWithPrefix("tf-acc-test")
	accountID := testIntegrationProjectLeadAccountID(t)
	projectScope := `  project_ids = [atlassian_jira_project.test.id]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testCheckAutomationRuleDestroyed,
			testCheckProjectDestroyed,
		),
		Steps: []resource.TestStep{
			{
				Config: testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks for the report.", projectScope),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(integrationRuleAddr, "id"),
					resource.TestCheckResourceAttr(integrationRuleAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(integrationRuleAddr, "global", "false"),
					resource.TestCheckResourceAttr(integrationRuleAddr, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(integrationRuleAddr, "project_ids.*", "atlassian_jira_project.test", "id"),
				),
			},
			{
				ResourceName:            integrationRuleAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"rule"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					for _, state := range states {
						if state.Ephemeral.Type != "atlassian_jira_automation_rule" {
							continue
						}
						rule := state.Attributes["rule"]
						for _, want := range []string{fmt.Sprintf(`"name":%q`, rName), `"type":"jira.issue.comment"`, `"schemaVersion"`} {
							if !strings.Contains(rule, want) {
								return fmt.Errorf("imported rule lacks %s: %s", want, rule)
							}
						}
						return nil
					}
					return fmt.Errorf("no automation rule imported")
				},
			},
			{
				Config: testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks, we are on it.", projectScope),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(integrationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				Config: testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks, we are on it.", projectScope+`
  enabled     = false`),
				Check: resource.TestCheckResourceAttr(integrationRuleAddr, "enabled", "false"),
			},
			{
				Config: testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks, we are on it.", `  project_type = "jira-software"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(integrationRuleAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(integrationRuleAddr, "project_type", "jira-software"),
					resource.TestCheckNoResourceAttr(integrationRuleAddr, "project_ids"),
				),
			},
			{
				Config: testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks, we are on it.", `  global = true`) + `
data "atlassian_jira_automation_rule" "test" {
  name = jsondecode(atlassian_jira_automation_rule.test.rule).name
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(integrationRuleAddr, "global", "true"),
					resource.TestCheckNoResourceAttr(integrationRuleAddr, "project_type"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_automation_rule.test", "id", integrationRuleAddr, "id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_automation_rule.test", "global", "true"),
				),
			},
		},
	})
}

// TestIntegrationAutomationRuleResource_drift changes and deletes the rule
// outside Terraform. The plan puts the configured rule back, and creates it
// again once it is gone.
func TestIntegrationAutomationRuleResource_drift(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	projectKey := "TFACC" + acctest.RandStringFromCharSet(4, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	rName := acctest.RandomWithPrefix("tf-acc-test")
	accountID := testIntegrationProjectLeadAccountID(t)
	config := testIntegrationAutomationRuleConfig(projectKey, rName, accountID, "Thanks for the report.",
		`  project_ids = [atlassian_jira_project.test.id]`)

	var ruleID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testCheckAutomationRuleDestroyed,
			testCheckProjectDestroyed,
		),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					ruleID = s.RootModule().Resources[integrationRuleAddr].Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() { editRuleOutOfBand(t, ruleID) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(integrationRuleAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(integrationRuleAddr, "enabled", "true"),
			},
			{
				PreConfig: func() {
					automation := integrationAutomationClient(t)
					if err := disableAndDeleteRule(context.Background(), automation, ruleID); err != nil {
						t.Fatalf("deleting rule out of band: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(integrationRuleAddr, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func integrationAutomationClient(t *testing.T) *atlassian.Client {
	t.Helper()
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	automation, err := client.Automation(context.Background())
	if err != nil {
		t.Fatalf("reaching the automation rule API: %s", err)
	}
	return automation
}

// editRuleOutOfBand renames the rule and disables it, as a change in Jira's
// UI would.
func editRuleOutOfBand(t *testing.T, uuid string) {
	t.Helper()
	ctx := context.Background()
	automation := integrationAutomationClient(t)
	rulePath := "/rule/" + atlassian.PathEscape(uuid)

	var resp struct {
		Rule map[string]any `json:"rule"`
	}
	if err := automation.Get(ctx, rulePath, &resp); err != nil {
		t.Fatalf("reading rule: %s", err)
	}
	rule := resp.Rule
	rule["name"] = rule["name"].(string) + "-renamed"
	rule["state"] = "DISABLED"
	for _, key := range []string{"uuid", "created", "updated"} {
		delete(rule, key)
	}
	if err := automation.Put(ctx, rulePath, map[string]any{"rule": rule}, nil); err != nil {
		t.Fatalf("editing rule: %s", err)
	}
}
