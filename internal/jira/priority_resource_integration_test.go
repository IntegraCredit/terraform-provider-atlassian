package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	resource.AddTestSweepers("atlassian_jira_priority", &resource.Sweeper{
		Name: "atlassian_jira_priority",
		// Test projects go first: their issues keep the priorities in use.
		Dependencies: []string{"atlassian_jira_priority_scheme", "atlassian_jira_project"},
		F:            sweepPriorities,
	})
}

func sweepPriorities(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()

	values, err := client.GetAllPages(ctx, "/rest/api/3/priority/search")
	if err != nil {
		return fmt.Errorf("listing priorities for sweep: %w", err)
	}
	for _, raw := range values {
		var priority struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &priority); err != nil || !strings.HasPrefix(priority.Name, "tf-acc-test-") {
			continue
		}
		if err := deleteTestPriority(ctx, client, priority.ID); err != nil {
			fmt.Printf("[WARN] Failed to delete priority %q (%s): %s\n", priority.Name, priority.ID, err)
		}
	}
	return nil
}

// deleteTestPriority deletes a priority outside Terraform. Jira puts every
// new priority in the default priority scheme and refuses to delete one that
// a scheme holds, so the priority first leaves the default scheme, and its
// issues there get the scheme's default priority.
func deleteTestPriority(ctx context.Context, client *atlassian.Client, id string) error {
	var schemes struct {
		IsLast bool `json:"isLast"`
		Values []struct {
			ID                json.Number `json:"id"`
			DefaultPriorityID json.Number `json:"defaultPriorityId"`
		} `json:"values"`
	}
	if err := client.Get(ctx, "/rest/api/3/priorityscheme?onlyDefault=true", &schemes); err != nil {
		return fmt.Errorf("finding the default priority scheme: %w", err)
	}
	if len(schemes.Values) != 1 {
		return fmt.Errorf("finding the default priority scheme: Jira lists %d", len(schemes.Values))
	}
	defaultScheme := schemes.Values[0]

	var priorities struct {
		Values []struct {
			ID string `json:"id"`
		} `json:"values"`
	}
	if err := client.Get(ctx, "/rest/api/3/priorityscheme/"+defaultScheme.ID.String()+"/priorities?maxResults=100", &priorities); err != nil {
		return fmt.Errorf("reading the default priority scheme: %w", err)
	}
	inDefault := false
	for _, priority := range priorities.Values {
		inDefault = inDefault || priority.ID == id
	}
	if inDefault {
		priorityID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		replacement, err := defaultScheme.DefaultPriorityID.Int64()
		if err != nil {
			return err
		}
		var needed struct {
			Values []json.RawMessage `json:"values"`
		}
		// Jira answers 500 unless both lists are there.
		suggest := map[string]interface{}{
			"schemeId": defaultScheme.ID, "startAt": 0, "maxResults": 50,
			"priorities": map[string][]int64{"add": {}, "remove": {priorityID}},
			"projects":   map[string][]int64{"add": {}},
		}
		if err := client.Post(ctx, "/rest/api/3/priorityscheme/mappings", suggest, &needed, atlassian.Idempotent()); err != nil {
			return fmt.Errorf("asking Jira which priorities need a mapping: %w", err)
		}
		update := map[string]interface{}{
			"priorities": map[string]interface{}{"remove": map[string][]int64{"ids": {priorityID}}},
		}
		if len(needed.Values) > 0 {
			update["mappings"] = map[string]interface{}{"in": map[string]int64{id: replacement}}
		}
		var result struct {
			Task *struct {
				ID string `json:"id"`
			} `json:"task"`
		}
		if err := client.Put(ctx, "/rest/api/3/priorityscheme/"+defaultScheme.ID.String(), update, &result); err != nil {
			return fmt.Errorf("removing priority %s from the default priority scheme: %w", id, err)
		}
		if result.Task != nil && result.Task.ID != "" {
			if err := client.WaitForTask(ctx, result.Task.ID); err != nil {
				return err
			}
		}
	}
	return deleteJiraTask(ctx, client, "/rest/api/3/priority/"+atlassian.PathEscape(id))
}

// deleteJiraTask sends a DELETE that Jira runs as a task and waits for the
// task, so the next read sees the delete. A 404 counts as deleted.
func deleteJiraTask(ctx context.Context, client *atlassian.Client, apiPath string) error {
	resp, err := client.Do(ctx, http.MethodDelete, apiPath, nil, atlassian.NoRedirect())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode != http.StatusSeeOther && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("DELETE %s: HTTP %d: %s", apiPath, resp.StatusCode, raw)
	}
	var task struct {
		ID string `json:"id"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &task); err != nil {
			return fmt.Errorf("decoding the task of DELETE %s: %w", apiPath, err)
		}
	}
	if task.ID == "" {
		location := resp.Header.Get("Location")
		task.ID = location[strings.LastIndex(location, "/")+1:]
	}
	if task.ID == "" {
		return nil
	}
	return client.WaitForTask(ctx, task.ID)
}

// systemPriorityAvatarIDs returns the IDs of Jira's system avatars for
// priorities, at least one.
func systemPriorityAvatarIDs(t *testing.T) []string {
	t.Helper()
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	var avatars struct {
		System []struct {
			ID json.Number `json:"id"`
		} `json:"system"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/avatar/priority/system", &avatars); err != nil {
		t.Fatalf("listing the system priority avatars: %s", err)
	}
	ids := make([]string, 0, len(avatars.System))
	for _, avatar := range avatars.System {
		ids = append(ids, avatar.ID.String())
	}
	if len(ids) == 0 {
		t.Fatal("no system priority avatars are listed")
	}
	return ids
}

func TestIntegrationPriorityResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	avatars := systemPriorityAvatarIDs(t)
	firstAvatarID, avatarID := avatars[0], avatars[len(avatars)-1]

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPriorityDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_priority" "test" {
  name         = %q
  description  = "Integration test priority (run %s)"
  status_color = "#4a6785"
  avatar_id    = %s
}
`, rName, testutil.RunID(), firstAvatarID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(priorityAddress, "id"),
					resource.TestCheckResourceAttr(priorityAddress, "name", rName),
					resource.TestCheckResourceAttr(priorityAddress, "status_color", "#4a6785"),
					resource.TestCheckResourceAttr(priorityAddress, "avatar_id", firstAvatarID),
					resource.TestCheckResourceAttrSet(priorityAddress, "icon_url"),
				),
			},
			{
				ResourceName:      priorityAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_priority" "test" {
  name         = "%s-upd"
  status_color = "#ff991f"
  avatar_id    = %s
}

data "atlassian_jira_priority" "test" {
  name = atlassian_jira_priority.test.name
}
`, rName, avatarID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(priorityAddress, "name", rName+"-upd"),
					resource.TestCheckResourceAttr(priorityAddress, "description", ""),
					resource.TestCheckResourceAttr(priorityAddress, "status_color", "#ff991f"),
					resource.TestCheckResourceAttr(priorityAddress, "avatar_id", avatarID),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_priority.test", "id", priorityAddress, "id"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_priority.test", "icon_url", priorityAddress, "icon_url"),
					resource.TestCheckResourceAttr("data.atlassian_jira_priority.test", "status_color", "#ff991f"),
				),
			},
		},
	})
}

func TestIntegrationPriorityResource_disappears(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	avatarID := systemPriorityAvatarIDs(t)[0]

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPriorityDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_priority" "test" {
  name         = %q
  status_color = "#4a6785"
  avatar_id    = %s
}
`, rName, avatarID),
				Check: func(s *terraform.State) error {
					client, err := testutil.SweepClient()
					if err != nil {
						return err
					}
					return deleteTestPriority(context.Background(), client, s.RootModule().Resources[priorityAddress].Primary.ID)
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// priorityTestIssue is an issue a test gives a priority, in a project the
// test creates.
type priorityTestIssue struct {
	client  *atlassian.Client
	project string
	key     string
}

// create creates an issue with the priority in the project.
func (i *priorityTestIssue) create(projectKey, priorityID string) error {
	ctx := context.Background()
	var project struct {
		ID         string `json:"id"`
		IssueTypes []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Subtask bool   `json:"subtask"`
		} `json:"issueTypes"`
	}
	if err := i.client.Get(ctx, "/rest/api/3/project/"+atlassian.PathEscape(projectKey), &project); err != nil {
		return fmt.Errorf("reading project %s: %w", projectKey, err)
	}
	issueType := ""
	for _, it := range project.IssueTypes {
		if !it.Subtask && (issueType == "" || it.Name == "Task") {
			issueType = it.ID
		}
	}
	if issueType == "" {
		return fmt.Errorf("project %s has no standard issue type", projectKey)
	}
	var created struct {
		Key string `json:"key"`
	}
	body := map[string]interface{}{"fields": map[string]interface{}{
		"project": map[string]string{"key": projectKey}, "issuetype": map[string]string{"id": issueType},
		"priority": map[string]string{"id": priorityID}, "summary": "Priority integration test",
	}}
	// Jira adds a new priority to the default priority scheme a moment
	// after it answers the create, and until then refuses it for the
	// scheme's projects.
	deadline := time.Now().Add(priorityIssueTimeout)
	for {
		err := i.client.Post(ctx, "/rest/api/3/issue", body, &created)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "The priority selected is invalid") {
			return fmt.Errorf("creating issue: %w", err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("creating issue: %w; %s", err, describeTestPriority(ctx, i.client, project.ID, priorityID))
		}
		time.Sleep(priorityIssuePoll)
	}
	i.project, i.key = projectKey, created.Key
	return nil
}

// describeTestPriority says which priority schemes hold the priority and
// whether Jira offers it in the project, for the error of an issue that Jira
// keeps refusing it.
func describeTestPriority(ctx context.Context, client *atlassian.Client, projectID, priorityID string) string {
	var schemes struct {
		Values []struct {
			ID      string `json:"id"`
			Schemes struct {
				Values []struct {
					Name string `json:"name"`
				} `json:"values"`
			} `json:"schemes"`
		} `json:"values"`
	}
	if err := client.Get(ctx, "/rest/api/3/priority/search?expand=schemes&id="+atlassian.QueryEscape(priorityID), &schemes); err != nil {
		return fmt.Sprintf("reading the schemes of priority %s: %s", priorityID, err)
	}
	var names []string
	for _, priority := range schemes.Values {
		if priority.ID != priorityID {
			continue
		}
		for _, scheme := range priority.Schemes.Values {
			names = append(names, strconv.Quote(scheme.Name))
		}
	}
	var offered struct {
		Values []struct {
			ID string `json:"id"`
		} `json:"values"`
	}
	if err := client.Get(ctx, "/rest/api/3/priority/search?projectId="+atlassian.QueryEscape(projectID)+
		"&id="+atlassian.QueryEscape(priorityID), &offered); err != nil {
		return fmt.Sprintf("priority %s is in the schemes [%s]; reading the project's priorities: %s",
			priorityID, strings.Join(names, ", "), err)
	}
	inProject := false
	for _, priority := range offered.Values {
		inProject = inProject || priority.ID == priorityID
	}
	return fmt.Sprintf("priority %s is in the schemes [%s], and Jira offers it in project %s: %t",
		priorityID, strings.Join(names, ", "), projectID, inProject)
}

// priorityIssueTimeout is how long create keeps trying an issue with a new
// priority. Jira has taken more than a minute to accept one.
const (
	priorityIssueTimeout = 3 * time.Minute
	priorityIssuePoll    = 2 * time.Second
)

// priority returns the ID of the issue's priority.
func (i *priorityTestIssue) priority() (string, error) {
	var issue struct {
		Fields struct {
			Priority *struct {
				ID string `json:"id"`
			} `json:"priority"`
		} `json:"fields"`
	}
	if err := i.client.Get(context.Background(), "/rest/api/3/issue/"+atlassian.PathEscape(i.key)+"?fields=priority", &issue); err != nil {
		return "", fmt.Errorf("reading %s: %w", i.key, err)
	}
	if issue.Fields.Priority == nil {
		return "", nil
	}
	return issue.Fields.Priority.ID, nil
}

// hasPriorityOf checks that the issue has the priority of the resource.
func (i *priorityTestIssue) hasPriorityOf(address string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		want := s.RootModule().Resources[address].Primary.ID
		got, err := i.priority()
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("issue %s has priority %s, want %s (%s)", i.key, got, want, address)
		}
		return nil
	}
}

// removeProject deletes the issue's project for good, with the issue, so
// that deleting the priorities does not depend on them. The test user may
// not delete issues, and a project in the trash keeps its issues.
func (i *priorityTestIssue) removeProject() error {
	if i.project == "" {
		return nil
	}
	if err := deleteProjectForGood(context.Background(), i.client, i.project); err != nil {
		return err
	}
	i.project, i.key = "", ""
	return nil
}

// TestIntegrationPriorityResource_deleteInUse deletes a priority that an
// issue has, in a project on the default priority scheme: the priority leaves
// the default scheme, and the issue gets the replace_with_id priority.
func TestIntegrationPriorityResource_deleteInUse(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	projectKey := "TFACC" + acctest.RandStringFromCharSet(5, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	avatarID := systemPriorityAvatarIDs(t)[0]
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

	project := fmt.Sprintf(`
resource "atlassian_jira_project" "test" {
  key              = %q
  name             = %q
  project_type_key = "software"
  lead_account_id  = %q
}
`, projectKey, rName, leadAccountID)
	// The priority the issue gets when the other is deleted.
	keep := fmt.Sprintf(`
resource "atlassian_jira_priority" "keep" {
  name         = "%s-keep"
  status_color = "#4a6785"
  avatar_id    = %s
}
`, rName, avatarID)
	const keepAddress = "atlassian_jira_priority.keep"
	var deletedID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckPriorityDestroyed,
		Steps: []resource.TestStep{
			{
				Config: project + keep + fmt.Sprintf(`
resource "atlassian_jira_priority" "test" {
  name            = %q
  status_color    = "#ff991f"
  avatar_id       = %s
  replace_with_id = atlassian_jira_priority.keep.id
}
`, rName, avatarID),
				Check: func(s *terraform.State) error {
					deletedID = s.RootModule().Resources[priorityAddress].Primary.ID
					if err := issue.create(projectKey, deletedID); err != nil {
						return err
					}
					return issue.hasPriorityOf(priorityAddress)(s)
				},
			},
			{
				Config: project + keep,
				Check: func(s *terraform.State) error {
					if err := issue.hasPriorityOf(keepAddress)(s); err != nil {
						return fmt.Errorf("after deleting priority %s: %w", deletedID, err)
					}
					return nil
				},
			},
			// Delete the project for good, with its issue, so the destroy can
			// delete the priority the issue has. The refresh finds the project
			// gone, and the rest has nothing to change.
			{
				PreConfig: func() {
					if err := issue.removeProject(); err != nil {
						t.Fatal(err)
					}
				},
				Config:           keep,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func testCheckPriorityDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_priority" {
			continue
		}
		var result interface{}
		statusCode, err := client.GetWithStatus(context.Background(), "/rest/api/3/priority/"+atlassian.PathEscape(rs.Primary.ID), &result)
		if err != nil {
			return fmt.Errorf("error checking priority %s destruction: %w", rs.Primary.ID, err)
		}
		if statusCode != http.StatusNotFound {
			return fmt.Errorf("priority %s still exists (status %d)", rs.Primary.ID, statusCode)
		}
	}
	return nil
}
