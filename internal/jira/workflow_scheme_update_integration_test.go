package jira_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// schemeUpdateTestConfig creates three statuses, one at a time, a workflow
// with all three and a short one without doing, and a scheme whose default
// is the full workflow until stage 5 and the short one from then on. The
// issue type gets the full workflow at stage 0 and from stage 4, and the
// short one at stages 1 to 3. Stages 2 to 4 map its issues in doing to todo,
// and stage 6 maps those of subtaskTypeID, which has the default workflow.
// From stage 3 the scheme has a new name. With withProject, a project uses
// the scheme.
func schemeUpdateTestConfig(name, projectKey, leadAccountID, issueTypeID, subtaskTypeID string, stage int, withProject bool) string {
	schemeName, workflow, defaultWorkflow, mapped, mappings := name, "full", "full", "", ""
	if stage >= 1 && stage <= 3 {
		workflow = "short"
	}
	if stage >= 5 {
		defaultWorkflow = "short"
	}
	switch {
	case stage >= 2 && stage <= 4:
		mapped = issueTypeID
	case stage >= 6:
		mapped = subtaskTypeID
	}
	if mapped != "" {
		mappings = fmt.Sprintf(`
  status_mappings = [{
    issue_type_id = %q
    old_status_id = atlassian_jira_status.doing.id
    new_status_id = atlassian_jira_status.todo.id
  }]
`, mapped)
	}
	if stage >= 3 {
		schemeName = name + "-renamed"
	}

	config := transitionsTestStatusesConfig(name) + fmt.Sprintf(`
resource "atlassian_jira_workflow" "full" {
  name        = "%[1]s-full"
  description = "Integration test (run %[2]s)"
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.doing.id,
    atlassian_jira_status.done.id,
  ]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
    }

    "11" = {
      name = "Start"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.doing.id
    }

    "21" = {
      name = "Finish"
      type = "DIRECTED"
      from = [atlassian_jira_status.doing.id]
      to   = atlassian_jira_status.done.id
    }

    "31" = {
      name = "Reset"
      type = "GLOBAL"
      to   = atlassian_jira_status.todo.id
    }
  }
}

resource "atlassian_jira_workflow" "short" {
  name        = "%[1]s-short"
  description = "Integration test (run %[2]s)"
  statuses = [
    atlassian_jira_status.todo.id,
    atlassian_jira_status.done.id,
  ]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.todo.id
    }

    "11" = {
      name = "Finish"
      type = "DIRECTED"
      from = [atlassian_jira_status.todo.id]
      to   = atlassian_jira_status.done.id
    }

    "21" = {
      name = "Reset"
      type = "GLOBAL"
      to   = atlassian_jira_status.todo.id
    }
  }
}

resource "atlassian_jira_workflow_scheme" "test" {
  name             = %[3]q
  description      = "Integration test (run %[2]s)"
  default_workflow = atlassian_jira_workflow.%[7]s.name
  issue_type_mappings = {
    %[4]q = atlassian_jira_workflow.%[5]s.name
  }
%[6]s}
`, name, testutil.RunID(), schemeName, issueTypeID, workflow, mappings, defaultWorkflow)
	if !withProject {
		return config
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
  workflow_scheme_id = atlassian_jira_workflow_scheme.test.id
}
`, projectKey, name, leadAccountID)
}

// schemeUpdateObjects are the IDs of what the scheme update test creates,
// for its cleanup.
type schemeUpdateObjects struct {
	project, scheme string
	workflows       []string
	statuses        []string
}

func (o *schemeUpdateObjects) record(s *terraform.State) error {
	id := func(address string) (string, error) {
		rs, ok := s.RootModule().Resources[address]
		if !ok {
			return "", fmt.Errorf("%s not in state", address)
		}
		return rs.Primary.ID, nil
	}
	var err error
	if o.project, err = id("atlassian_jira_project.test"); err != nil {
		return err
	}
	if o.scheme, err = id("atlassian_jira_workflow_scheme.test"); err != nil {
		return err
	}
	o.workflows, o.statuses = nil, nil
	for _, name := range []string{"full", "short"} {
		workflowID, err := id("atlassian_jira_workflow." + name)
		if err != nil {
			return err
		}
		o.workflows = append(o.workflows, workflowID)
	}
	for _, name := range []string{"todo", "doing", "done"} {
		statusID, err := id("atlassian_jira_status." + name)
		if err != nil {
			return err
		}
		o.statuses = append(o.statuses, statusID)
	}
	return nil
}

// deleteProject deletes the project for good, with its issues, so the
// scheme can be deleted.
func (o *schemeUpdateObjects) deleteProject(client *atlassian.Client) error {
	if o.project == "" {
		return nil
	}
	if _, err := client.DeleteWithStatus(context.Background(),
		"/rest/api/3/project/"+atlassian.PathEscape(o.project)+"?enableUndo=false"); err != nil {
		return fmt.Errorf("deleting project %s: %w", o.project, err)
	}
	o.project = ""
	return nil
}

// cleanup deletes whatever a failed run left. After a clean run everything
// is gone and Jira answers 404.
func (o *schemeUpdateObjects) cleanup(t *testing.T, client *atlassian.Client) {
	if err := o.deleteProject(client); err != nil {
		t.Logf("cleanup: %s", err)
	}
	var paths []string
	if o.scheme != "" {
		paths = append(paths, "/rest/api/3/workflowscheme/"+atlassian.PathEscape(o.scheme))
	}
	for _, id := range o.workflows {
		paths = append(paths, "/rest/api/3/workflow/"+atlassian.PathEscape(id))
	}
	for _, id := range o.statuses {
		paths = append(paths, "/rest/api/3/statuses?id="+atlassian.QueryEscape(id))
	}
	for _, p := range paths {
		if _, err := client.DeleteWithStatus(context.Background(), p); err != nil {
			t.Logf("cleanup: %s", err)
		}
	}
}

// standardIssueTypeID returns the ID of the site's global Task issue type,
// or of another global standard issue type when it has none.
func standardIssueTypeID(client *atlassian.Client) (string, error) {
	var types []struct {
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		Subtask bool            `json:"subtask"`
		Scope   *map[string]any `json:"scope"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/issuetype", &types); err != nil {
		return "", fmt.Errorf("listing issue types: %w", err)
	}
	found := ""
	for _, it := range types {
		if it.Subtask || it.Scope != nil {
			continue
		}
		if found == "" || it.Name == "Task" {
			found = it.ID
		}
	}
	if found == "" {
		return "", fmt.Errorf("the site has no global standard issue type")
	}
	return found, nil
}

// createIssueOfType creates an issue of the issue type in the project.
func createIssueOfType(client *atlassian.Client, projectKey, issueTypeID string) (*inUseIssue, error) {
	var created struct {
		Key string `json:"key"`
	}
	body := map[string]interface{}{"fields": map[string]interface{}{
		"project": map[string]string{"key": projectKey}, "issuetype": map[string]string{"id": issueTypeID},
		"summary": "Workflow scheme update integration test",
	}}
	if err := client.Post(context.Background(), "/rest/api/3/issue", body, &created); err != nil {
		return nil, fmt.Errorf("creating issue: %w", err)
	}
	return &inUseIssue{client: client, key: created.Key}, nil
}

// subtaskIssueTypeID returns the ID of the site's global sub-task issue type,
// which new projects get next to the standard one.
func subtaskIssueTypeID(client *atlassian.Client) (string, error) {
	var types []struct {
		ID      string          `json:"id"`
		Subtask bool            `json:"subtask"`
		Scope   *map[string]any `json:"scope"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/issuetype", &types); err != nil {
		return "", fmt.Errorf("listing issue types: %w", err)
	}
	for _, it := range types {
		if it.Subtask && it.Scope == nil {
			return it.ID, nil
		}
	}
	return "", fmt.Errorf("the site has no global sub-task issue type")
}

// projectIssueTypeIDs returns the sorted IDs of the project's issue types.
func projectIssueTypeIDs(client *atlassian.Client, projectKey string) ([]string, error) {
	var project struct {
		IssueTypes []struct {
			ID string `json:"id"`
		} `json:"issueTypes"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/project/"+atlassian.PathEscape(projectKey), &project); err != nil {
		return nil, fmt.Errorf("reading project %s: %w", projectKey, err)
	}
	var ids []string
	for _, it := range project.IssueTypes {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

// createSubtask creates a sub-task of the issue type under the parent issue.
func createSubtask(client *atlassian.Client, projectKey, issueTypeID, parentKey string) (*inUseIssue, error) {
	var created struct {
		Key string `json:"key"`
	}
	body := map[string]interface{}{"fields": map[string]interface{}{
		"project": map[string]string{"key": projectKey}, "issuetype": map[string]string{"id": issueTypeID},
		"parent": map[string]string{"key": parentKey}, "summary": "Workflow scheme update integration test sub-task",
	}}
	if err := client.Post(context.Background(), "/rest/api/3/issue", body, &created); err != nil {
		return nil, fmt.Errorf("creating sub-task: %w", err)
	}
	return &inUseIssue{client: client, key: created.Key}, nil
}

// TestIntegrationWorkflowSchemeResource_updateInUse changes a workflow scheme
// that a project uses and that has an issue in doing. Giving the issue type a
// workflow without doing fails, before Jira changes anything, until a status
// mapping says where the issue goes; with one, Jira moves the issue, with no
// draft scheme. A new name applies at once, and so does giving the issue type
// its full workflow back, which needs no mapping. A new default workflow
// without doing then needs a mapping for the sub-task issue type, which has
// the default workflow and an issue in doing. Jira lists it by issue type, as
// it does an issue type the scheme maps, and moves the sub-task with it.
func TestIntegrationWorkflowSchemeResource_updateInUse(t *testing.T) {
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
	objects := &schemeUpdateObjects{}
	t.Cleanup(func() { objects.cleanup(t, client) })
	var issue, subtask *inUseIssue

	config := func(stage int) string {
		return schemeUpdateTestConfig(rName, projectKey, leadAccountID, issueTypeID, subtaskTypeID, stage, true)
	}
	update := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(schemeAddress, plancheck.ResourceActionUpdate)},
	}

	// issueIn checks that the issue *which points to is in the named status.
	issueIn := func(which **inUseIssue, status string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			got, err := (*which).status()
			if err != nil {
				return err
			}
			if want := s.RootModule().Resources["atlassian_jira_status."+status].Primary.ID; got != want {
				return fmt.Errorf("%s is in status %s, want %s (%s)", (*which).key, got, status, want)
			}
			return nil
		}
	}

	// schemeAsInJira checks the scheme as Jira holds it: its name, its
	// default workflow, the issue type's workflow, and no draft.
	schemeAsInJira := func(name, defaultWorkflow, workflow string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id := s.RootModule().Resources[schemeAddress].Primary.ID
			var scheme struct {
				Name              string            `json:"name"`
				DefaultWorkflow   string            `json:"defaultWorkflow"`
				IssueTypeMappings map[string]string `json:"issueTypeMappings"`
			}
			if err := client.Get(context.Background(), "/rest/api/3/workflowscheme/"+atlassian.PathEscape(id), &scheme); err != nil {
				return err
			}
			workflowName := func(w string) string {
				return s.RootModule().Resources["atlassian_jira_workflow."+w].Primary.Attributes["name"]
			}
			wantDefault, wantWorkflow := workflowName(defaultWorkflow), workflowName(workflow)
			if scheme.Name != name || scheme.DefaultWorkflow != wantDefault || scheme.IssueTypeMappings[issueTypeID] != wantWorkflow {
				return fmt.Errorf("scheme %s is %q with default %q and issue type %s on %q, want %q, %q and %q",
					id, scheme.Name, scheme.DefaultWorkflow, issueTypeID, scheme.IssueTypeMappings[issueTypeID],
					name, wantDefault, wantWorkflow)
			}
			var draft map[string]interface{}
			status, err := client.GetWithStatus(context.Background(),
				"/rest/api/3/workflowscheme/"+atlassian.PathEscape(id)+"/draft", &draft)
			if err != nil {
				return err
			}
			if status != http.StatusNotFound {
				return fmt.Errorf("workflow scheme %s has a draft: %v", id, draft)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		// The destroy deleted everything, so the cleanup has nothing left to do.
		CheckDestroy: func(s *terraform.State) error {
			if err := testCheckWorkflowDestroyed(s); err != nil {
				return err
			}
			*objects = schemeUpdateObjects{}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(0),
				Check: resource.ComposeAggregateTestCheckFunc(
					objects.record,
					resource.TestCheckResourceAttrPair(
						"atlassian_jira_project_workflow_scheme.test", "workflow_scheme_id", schemeAddress, "id"),
				),
			},
			// With an issue in doing, the short workflow needs a mapping for it.
			{
				PreConfig: func() {
					var err error
					if issue, err = createIssueOfType(client, projectKey, issueTypeID); err != nil {
						t.Fatal(err)
					}
					if err := issue.transition("11"); err != nil {
						t.Fatal(err)
					}
				},
				Config: config(1),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Status mappings needed.*issue type %s, status \d+ \(%s-doing\).*`+
					`Nothing was changed in Jira`, issueTypeID, rName)),
			},
			{
				Config:           config(0),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					issueIn(&issue, "doing"),
					schemeAsInJira(rName, "full", "full"),
				),
			},
			// With the mapping, Jira moves the issue to todo.
			{
				Config:           config(2),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(schemeAddress, "issue_type_mappings."+issueTypeID,
						"atlassian_jira_workflow.short", "name"),
					issueIn(&issue, "todo"),
					schemeAsInJira(rName, "full", "short"),
				),
			},
			{
				Config:   config(2),
				PlanOnly: true,
			},
			// A new name applies to the scheme in use.
			{
				Config:           config(3),
				ConfigPlanChecks: update,
				Check:            schemeAsInJira(rName+"-renamed", "full", "short"),
			},
			// The full workflow has every status of the short one, so Jira
			// needs no mapping and the configured one is not sent.
			{
				Config:           config(4),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					issueIn(&issue, "todo"),
					schemeAsInJira(rName+"-renamed", "full", "full"),
				),
			},
			// The short default workflow takes doing away from the sub-task
			// issue type, which has a sub-task in doing.
			{
				PreConfig: func() {
					ids, err := projectIssueTypeIDs(client, projectKey)
					if err != nil {
						t.Fatal(err)
					}
					if want := []string{issueTypeID, subtaskTypeID}; !slices.Equal(ids, slices.Sorted(slices.Values(want))) {
						t.Fatalf("project %s has issue types %v; the test expects only %v", projectKey, ids, want)
					}
					if subtask, err = createSubtask(client, projectKey, subtaskTypeID, issue.key); err != nil {
						t.Fatal(err)
					}
					if err := subtask.transition("11"); err != nil {
						t.Fatal(err)
					}
				},
				Config: config(5),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Status mappings needed.*issue type %s, status \d+ \(%s-doing\).*`+
					`Nothing was changed in Jira`, subtaskTypeID, rName)),
			},
			{
				Config:           config(4),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					issueIn(&subtask, "doing"),
					schemeAsInJira(rName+"-renamed", "full", "full"),
				),
			},
			// With the mapping for the sub-task issue type, Jira moves the sub-task to todo.
			{
				Config:           config(6),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(schemeAddress, "default_workflow", "atlassian_jira_workflow.short", "name"),
					issueIn(&subtask, "todo"),
					issueIn(&issue, "todo"),
					schemeAsInJira(rName+"-renamed", "short", "full"),
				),
			},
			{
				Config:            config(6),
				ResourceName:      schemeAddress,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					// Jira does not keep status mappings.
					"status_mappings",
				},
			},
			// Delete the project for good, so the destroy can delete the
			// scheme. The refresh finds the project and its scheme
			// assignment gone, and the rest has nothing to change.
			{
				PreConfig: func() {
					if err := objects.deleteProject(client); err != nil {
						t.Fatal(err)
					}
				},
				Config: schemeUpdateTestConfig(rName, projectKey, leadAccountID, issueTypeID, subtaskTypeID, 6, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
