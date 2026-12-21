package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	resource.AddTestSweepers("atlassian_jira_priority_scheme", &resource.Sweeper{
		Name: "atlassian_jira_priority_scheme",
		F:    sweepPrioritySchemes,
	})
}

// sweepPrioritySchemes deletes the test schemes, after removing their
// projects, which Jira requires.
func sweepPrioritySchemes(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()

	values, err := client.GetAllPages(ctx, "/rest/api/3/priorityscheme")
	if err != nil {
		return fmt.Errorf("listing priority schemes for sweep: %w", err)
	}
	for _, raw := range values {
		var scheme struct {
			ID                json.Number `json:"id"`
			Name              string      `json:"name"`
			DefaultPriorityID json.Number `json:"defaultPriorityId"`
		}
		if err := json.Unmarshal(raw, &scheme); err != nil || !strings.HasPrefix(scheme.Name, "tf-acc-test-") {
			continue
		}
		if err := sweepPriorityScheme(ctx, client, scheme.ID.String(), scheme.Name, scheme.DefaultPriorityID.String()); err != nil {
			fmt.Printf("[WARN] Failed to delete priority scheme %q (%s): %s\n", scheme.Name, scheme.ID, err)
		}
	}
	return nil
}

func sweepPriorityScheme(ctx context.Context, client *atlassian.Client, id, name, defaultPriorityID string) error {
	schemePath := "/rest/api/3/priorityscheme/" + atlassian.PathEscape(id)
	projects, err := client.GetAllPages(ctx, schemePath+"/projects")
	if err != nil {
		return fmt.Errorf("listing its projects: %w", err)
	}
	var projectIDs []int64
	for _, raw := range projects {
		var project struct {
			ID json.Number `json:"id"`
		}
		if err := json.Unmarshal(raw, &project); err != nil {
			return err
		}
		n, err := project.ID.Int64()
		if err != nil {
			return err
		}
		projectIDs = append(projectIDs, n)
	}
	if len(projectIDs) > 0 {
		defaultPriority, err := strconv.ParseInt(defaultPriorityID, 10, 64)
		if err != nil {
			return err
		}
		body := map[string]interface{}{
			"name": name, "defaultPriorityId": defaultPriority,
			"projects": map[string]interface{}{"remove": map[string]interface{}{"ids": projectIDs}},
			"mappings": map[string]interface{}{"out": map[string]int64{}},
		}
		var result struct {
			Task *struct {
				ID string `json:"id"`
			} `json:"task"`
		}
		if err := client.Put(ctx, schemePath, body, &result); err != nil {
			return fmt.Errorf("removing its projects: %w", err)
		}
		if result.Task != nil && result.Task.ID != "" {
			if err := client.WaitForTask(ctx, result.Task.ID); err != nil {
				return fmt.Errorf("removing its projects: %w", err)
			}
		}
	}
	_, err = client.DeleteWithStatus(ctx, schemePath)
	return err
}

// prioritySchemeTestPriorities creates priorities a, b and c.
func prioritySchemeTestPriorities(t *testing.T, name string) string {
	avatarID := systemPriorityAvatarIDs(t)[0]
	config := ""
	// One after another: Jira adds each new priority to the default priority
	// scheme in the background, and has refused one created together with
	// others for issues for minutes.
	dependsOn := ""
	for _, p := range []string{"a", "b", "c"} {
		config += fmt.Sprintf(`
resource "atlassian_jira_priority" "%[2]s" {
  name         = "%[1]s-%[2]s"
  status_color = "#4a6785"
  avatar_id    = %[3]s%[4]s
}
`, name, p, avatarID, dependsOn)
		dependsOn = fmt.Sprintf("\n  depends_on   = [atlassian_jira_priority.%s]", p)
	}
	return config
}

func TestIntegrationPrioritySchemeResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	priorities := prioritySchemeTestPriorities(t, rName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPrioritySchemeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: priorities + fmt.Sprintf(`
resource "atlassian_jira_priority_scheme" "test" {
  name                = %q
  description         = "Integration test priority scheme (run %s)"
  default_priority_id = atlassian_jira_priority.a.id
  priority_ids        = [atlassian_jira_priority.a.id, atlassian_jira_priority.b.id]
}
`, rName, testutil.RunID()),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(prioritySchemeAddress, "id"),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "name", rName),
					resource.TestCheckResourceAttrPair(prioritySchemeAddress, "default_priority_id", "atlassian_jira_priority.a", "id"),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "2"),
					resource.TestCheckNoResourceAttr(prioritySchemeAddress, "project_ids"),
				),
			},
			{
				ResourceName:      prioritySchemeAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: priorities + fmt.Sprintf(`
resource "atlassian_jira_priority_scheme" "test" {
  name                = "%s-upd"
  default_priority_id = atlassian_jira_priority.b.id
  priority_ids = [
    atlassian_jira_priority.a.id,
    atlassian_jira_priority.b.id,
    atlassian_jira_priority.c.id,
  ]
}
`, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "name", rName+"-upd"),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "description", ""),
					resource.TestCheckResourceAttrPair(prioritySchemeAddress, "default_priority_id", "atlassian_jira_priority.b", "id"),
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "3"),
				),
			},
			{
				// No issue has priority a, so removing it needs no mapping.
				Config: priorities + fmt.Sprintf(`
resource "atlassian_jira_priority_scheme" "test" {
  name                = "%s-upd"
  default_priority_id = atlassian_jira_priority.b.id
  priority_ids        = [atlassian_jira_priority.b.id, atlassian_jira_priority.c.id]
}

data "atlassian_jira_priority_scheme" "test" {
  name = atlassian_jira_priority_scheme.test.name
}
`, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "2"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_priority_scheme.test", "id", prioritySchemeAddress, "id"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_priority_scheme.test", "default_priority_id", prioritySchemeAddress, "default_priority_id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "priority_ids.#", "2"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "project_ids.#", "0"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority_scheme.test", "is_default", "false"),
				),
			},
		},
	})
}

// TestIntegrationPrioritySchemeResource_projects adds a project whose issue
// has a priority the scheme lacks, which in_mappings moves. It then removes
// the priority the issue has: without a mapping for it the change fails
// before Jira changes anything, and with one Jira moves the issue. The
// project is then deleted for good, and the scheme with it out of the way.
func TestIntegrationPrioritySchemeResource_projects(t *testing.T) {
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
	issue := &priorityTestIssue{client: client, project: projectKey}
	t.Cleanup(func() {
		if err := issue.removeProject(); err != nil {
			t.Logf("cleanup: %s", err)
		}
	})

	priorities := prioritySchemeTestPriorities(t, rName)
	// When a project leaves the default priority scheme, Jira asks for an
	// "in" mapping for every priority of that scheme the new one lacks,
	// whether issues have it or not: on the test site, other tests'
	// priorities too. The data source lists them.
	defaultScheme := fmt.Sprintf(`
data "atlassian_jira_priority_scheme" "default" {
  name = %q
}
`, testDefaultPrioritySchemeName(t, client))
	base := priorities + fmt.Sprintf(`
resource "atlassian_jira_project" "test" {
  key              = %q
  name             = %q
  project_type_key = "software"
  lead_account_id  = %q
}
`, projectKey, rName, leadAccountID)
	scheme := func(priorities, mappings string) string {
		return base + fmt.Sprintf(`
resource "atlassian_jira_priority_scheme" "test" {
  name                = %q
  description         = "Integration test priority scheme (run %s)"
  default_priority_id = atlassian_jira_priority.a.id
  priority_ids        = [%s]
  project_ids         = [atlassian_jira_project.test.id]
  in_mappings         = { %s }
}
`, rName, testutil.RunID(), priorities, mappings)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPrioritySchemeDestroyed,
		Steps: []resource.TestStep{
			{
				// The project starts on the default priority scheme, which
				// has every priority.
				Config: base,
				Check: func(s *terraform.State) error {
					if err := issue.create(projectKey, s.RootModule().Resources["atlassian_jira_priority.c"].Primary.ID); err != nil {
						return err
					}
					return issue.hasPriorityOf("atlassian_jira_priority.c")(s)
				},
			},
			{
				// Every priority of the default scheme but a and b, c among
				// them, goes to b.
				Config: defaultScheme + scheme(`atlassian_jira_priority.a.id, atlassian_jira_priority.b.id`,
					`for id in setsubtract(data.atlassian_jira_priority_scheme.default.priority_ids, `+
						`[atlassian_jira_priority.a.id, atlassian_jira_priority.b.id]) : id => atlassian_jira_priority.b.id`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "project_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair(prioritySchemeAddress, "project_ids.*", "atlassian_jira_project.test", "id"),
					issue.hasPriorityOf("atlassian_jira_priority.b"),
				),
			},
			{
				ResourceName:            prioritySchemeAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"in_mappings"},
			},
			{
				// The issue now has priority b, and in_mappings does not say
				// where it goes.
				Config: scheme(`atlassian_jira_priority.a.id`,
					`(atlassian_jira_priority.c.id) = atlassian_jira_priority.a.id`),
				ExpectError: regexp.MustCompile(`Priority mappings needed`),
			},
			{
				Config: scheme(`atlassian_jira_priority.a.id`,
					`(atlassian_jira_priority.b.id) = atlassian_jira_priority.a.id`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(prioritySchemeAddress, "priority_ids.#", "1"),
					issue.hasPriorityOf("atlassian_jira_priority.a"),
				),
			},
			// Delete the project for good, with its issue, so the destroy can
			// delete the priority the issue has, then the scheme, which no
			// longer has the project.
			{
				PreConfig: func() {
					if err := issue.removeProject(); err != nil {
						t.Fatal(err)
					}
				},
				Config: priorities,
			},
		},
	})
}

// testDefaultPrioritySchemeName returns the name of Jira's default priority
// scheme, which the scheme data source finds by.
func testDefaultPrioritySchemeName(t *testing.T, client *atlassian.Client) string {
	t.Helper()
	var schemes struct {
		Values []struct {
			Name string `json:"name"`
			// The spec lists both isDefault and default.
			IsDefault bool `json:"isDefault"`
			Default   bool `json:"default"`
		} `json:"values"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/priorityscheme?onlyDefault=true", &schemes); err != nil {
		t.Fatalf("finding the default priority scheme: %s", err)
	}
	for _, scheme := range schemes.Values {
		if scheme.IsDefault || scheme.Default {
			t.Logf("The default priority scheme is %q", scheme.Name)
			return scheme.Name
		}
	}
	t.Fatal("finding the default priority scheme: Jira lists none")
	return ""
}

func testCheckPrioritySchemeDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_priority_scheme" {
			continue
		}
		values, err := client.GetAllPages(context.Background(), "/rest/api/3/priorityscheme?schemeId="+atlassian.QueryEscape(rs.Primary.ID))
		if err != nil {
			return fmt.Errorf("error checking priority scheme %s destruction: %w", rs.Primary.ID, err)
		}
		if len(values) > 0 {
			return fmt.Errorf("priority scheme %s still exists", rs.Primary.ID)
		}
	}
	return testCheckPriorityDestroyed(s)
}
