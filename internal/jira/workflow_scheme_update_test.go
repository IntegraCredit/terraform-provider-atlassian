package jira_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

const schemeAddress = "atlassian_jira_workflow_scheme.test"

// inUseSchemeConfig is a scheme with the given default workflow, a workflow
// for issue type 10001, and status mappings, each "issue type:old:new".
func inUseSchemeConfig(defaultWorkflow, issueTypeWorkflow string, mappings ...string) string {
	statusMappings := ""
	if len(mappings) > 0 {
		var entries []string
		for _, m := range mappings {
			parts := strings.Split(m, ":")
			entries = append(entries, fmt.Sprintf(
				"    { issue_type_id = %q, old_status_id = %q, new_status_id = %q },", parts[0], parts[1], parts[2]))
		}
		statusMappings = "\n  status_mappings = [\n" + strings.Join(entries, "\n") + "\n  ]\n"
	}
	return fmt.Sprintf(`
resource "atlassian_jira_workflow_scheme" "test" {
  name             = "tf-test-scheme-in-use"
  description      = "A scheme a project uses"
  default_workflow = %q
  issue_type_mappings = {
    "10001" = %q
  }
%s}
`, defaultWorkflow, issueTypeWorkflow, statusMappings)
}

func newInUseSchemeServer(t *testing.T) *workflowSchemeMockState {
	t.Helper()
	state := &workflowSchemeMockState{}
	server := newWorkflowSchemeMockServer(state)
	t.Cleanup(server.Close)
	t.Setenv("ATLASSIAN_URL", server.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
	return state
}

// checkScheme checks what the fake holds: the updates sent, the scheme's
// default workflow and issue type mappings, and the status of the issue of
// each issue type.
func checkScheme(state *workflowSchemeMockState, updates int, defaultWorkflow, issueTypeWorkflow string,
	issueStatus map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		state.mu.Lock()
		defer state.mu.Unlock()
		if len(state.updates) != updates {
			return fmt.Errorf("Jira got %d updates, want %d", len(state.updates), updates)
		}
		if state.defaultWorkflow != defaultWorkflow || state.issueTypeMappings["10001"] != issueTypeWorkflow {
			return fmt.Errorf("scheme has default %q and issue type 10001 %q, want %q and %q",
				state.defaultWorkflow, state.issueTypeMappings["10001"], defaultWorkflow, issueTypeWorkflow)
		}
		if !reflect.DeepEqual(state.issueStatus, issueStatus) {
			return fmt.Errorf("issue statuses %v, want %v", state.issueStatus, issueStatus)
		}
		return nil
	}
}

// checkLastUpdate compares the last update Jira got with want, a JSON document.
func checkLastUpdate(state *workflowSchemeMockState, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		state.mu.Lock()
		defer state.mu.Unlock()
		if len(state.updates) == 0 {
			return fmt.Errorf("Jira got no update")
		}
		var got, wantDoc interface{}
		if err := json.Unmarshal(state.updates[len(state.updates)-1], &got); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(want), &wantDoc); err != nil {
			return err
		}
		if !reflect.DeepEqual(got, wantDoc) {
			return fmt.Errorf("update sent:\n%s\nwant:\n%s", state.updates[len(state.updates)-1], want)
		}
		return nil
	}
}

// TestAccWorkflowSchemeResource_updateInUse changes a scheme a project uses.
// A new workflow for an issue type that drops a status sends the mapping for
// it, with the scheme's version, and waits for the task that moves the issue.
// A change whose mapping is missing fails before Jira changes anything and
// names the mapping. Changing only the mappings sends nothing. An import has
// no mappings.
func TestAccWorkflowSchemeResource_updateInUse(t *testing.T) {
	state := newInUseSchemeServer(t)
	update := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(schemeAddress, plancheck.ResourceActionUpdate)},
	}
	issueTypeChanged := inUseSchemeConfig("Old Workflow", "New Workflow", "10001:3:10000")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: inUseSchemeConfig("Old Workflow", "Old Workflow"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(schemeAddress, "status_mappings.#"),
					checkScheme(state, 0, "Old Workflow", "Old Workflow", nil),
				),
			},
			// A project now uses the scheme, with issues of both issue types in
			// progress. Jira names the task only in the Location header.
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.inUse = true
					state.issueStatus = map[string]string{"10001": "3", "10002": "3"}
					state.noTaskBody = true
				},
				Config:           issueTypeChanged,
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schemeAddress, "issue_type_mappings.10001", "New Workflow"),
					resource.TestCheckResourceAttr(schemeAddress, "status_mappings.#", "1"),
					checkScheme(state, 1, "Old Workflow", "New Workflow", map[string]string{"10001": "10000", "10002": "3"}),
					checkLastUpdate(state, `{
  "id": "10000", "name": "tf-test-scheme-in-use", "description": "A scheme a project uses",
  "version": {"id": "version-1", "versionNumber": 1},
  "defaultWorkflowId": "wf-old",
  "workflowsForIssueTypes": [{"issueTypeIds": ["10001"], "workflowId": "wf-new"}],
  "statusMappingsByIssueTypeOverride": [
    {"issueTypeId": "10001", "statusMappings": [{"oldStatusId": "3", "newStatusId": "10000"}]}
  ]
}`),
					func(*terraform.State) error {
						state.mu.Lock()
						defer state.mu.Unlock()
						if state.taskPolls == 0 {
							return fmt.Errorf("the provider did not wait for the task")
						}
						return nil
					},
				),
			},
			{
				Config:   issueTypeChanged,
				PlanOnly: true,
			},
			// The new default drops In Progress for issue type 10002 too.
			{
				Config:      inUseSchemeConfig("New Workflow", "New Workflow", "10001:3:10000"),
				ExpectError: regexp.MustCompile(`(?s)Status mappings needed.*issue type 10002, status 3 \(In Progress\).*Nothing was changed in Jira`),
			},
			{
				Config:           issueTypeChanged,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            checkScheme(state, 1, "Old Workflow", "New Workflow", map[string]string{"10001": "10000", "10002": "3"}),
			},
			// With the mapping, the change applies. Jira names the task only in
			// the body this time.
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.noTaskBody = false
					state.noTaskLocation = true
				},
				Config:           inUseSchemeConfig("New Workflow", "New Workflow", "10001:3:10000", "10002:3:10002"),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schemeAddress, "default_workflow", "New Workflow"),
					checkScheme(state, 2, "New Workflow", "New Workflow", map[string]string{"10001": "10000", "10002": "10002"}),
					checkLastUpdate(state, `{
  "id": "10000", "name": "tf-test-scheme-in-use", "description": "A scheme a project uses",
  "version": {"id": "version-2", "versionNumber": 2},
  "defaultWorkflowId": "wf-new",
  "workflowsForIssueTypes": [{"issueTypeIds": ["10001"], "workflowId": "wf-new"}],
  "statusMappingsByIssueTypeOverride": [
    {"issueTypeId": "10002", "statusMappings": [{"oldStatusId": "3", "newStatusId": "10002"}]}
  ]
}`),
				),
			},
			// Dropping the mappings changes nothing in Jira.
			{
				Config:           inUseSchemeConfig("New Workflow", "New Workflow"),
				ConfigPlanChecks: update,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(schemeAddress, "status_mappings.#"),
					checkScheme(state, 2, "New Workflow", "New Workflow", map[string]string{"10001": "10000", "10002": "10002"}),
				),
			},
			{
				ResourceName:      schemeAddress,
				ImportState:       true,
				ImportStateId:     "10000",
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccWorkflowSchemeResource_updateAppliedThenServerError applies an update
// that Jira answers with 502. The client does not retry the POST, so the apply
// fails after one update, and the next plan finds the scheme already updated.
// A 409 fails too.
func TestAccWorkflowSchemeResource_updateAppliedThenServerError(t *testing.T) {
	state := newInUseSchemeServer(t)
	renamed := strings.Replace(inUseSchemeConfig("Old Workflow", "Old Workflow"),
		`"A scheme a project uses"`, `"Renamed"`, 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: inUseSchemeConfig("Old Workflow", "Old Workflow"),
			},
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.serverErrorAfterApply = true
				},
				Config:      renamed,
				ExpectError: regexp.MustCompile(`(?s)server error \(HTTP 502\) and may have applied.*Bad gateway`),
			},
			{
				Config:           renamed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(schemeAddress, "description", "Renamed"),
					func(*terraform.State) error {
						state.mu.Lock()
						defer state.mu.Unlock()
						if len(state.updates) != 1 || state.description != "Renamed" {
							return fmt.Errorf("Jira applied %d updates and has description %q, want 1 and Renamed",
								len(state.updates), state.description)
						}
						return nil
					},
				),
			},
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.conflict = true
				},
				Config:      inUseSchemeConfig("Old Workflow", "Old Workflow"),
				ExpectError: regexp.MustCompile(`the update was refused \(HTTP 409\)`),
			},
		},
	})
}

// TestAccWorkflowSchemeResource_updateRetriesReads answers each read the
// update makes with 502 once. The reads change nothing, so the client retries
// them and the update applies.
func TestAccWorkflowSchemeResource_updateRetriesReads(t *testing.T) {
	state := newInUseSchemeServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: inUseSchemeConfig("Old Workflow", "Old Workflow"),
			},
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.inUse = true
					state.issueStatus = map[string]string{"10001": "3"}
					state.readServerErrors = map[string]bool{
						"/rest/api/3/workflowscheme/read":            true,
						"/rest/api/3/workflows":                      true,
						"/rest/api/3/workflowscheme/update/mappings": true,
					}
				},
				Config: inUseSchemeConfig("Old Workflow", "New Workflow", "10001:3:10000"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkScheme(state, 1, "Old Workflow", "New Workflow", map[string]string{"10001": "10000"}),
					func(*terraform.State) error {
						state.mu.Lock()
						defer state.mu.Unlock()
						if len(state.readServerErrors) > 0 {
							return fmt.Errorf("these reads were never sent: %v", state.readServerErrors)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccWorkflowSchemeResource_updateTaskRateLimited answers the first read
// of the update's task with 429. The provider reads the task again and does
// not send the update a second time.
func TestAccWorkflowSchemeResource_updateTaskRateLimited(t *testing.T) {
	state := newInUseSchemeServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: inUseSchemeConfig("Old Workflow", "Old Workflow"),
			},
			{
				PreConfig: func() {
					state.mu.Lock()
					defer state.mu.Unlock()
					state.inUse = true
					state.issueStatus = map[string]string{"10001": "3"}
					state.rateLimitTask = true
				},
				Config: inUseSchemeConfig("Old Workflow", "New Workflow", "10001:3:10000"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkScheme(state, 1, "Old Workflow", "New Workflow", map[string]string{"10001": "10000"}),
					func(*terraform.State) error {
						state.mu.Lock()
						defer state.mu.Unlock()
						if state.rateLimitTask {
							return fmt.Errorf("the provider never read the task")
						}
						if state.taskPolls == 0 {
							return fmt.Errorf("the provider did not read the task again after the 429")
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccWorkflowSchemeResource_updateUnknownWorkflow fails, before Jira
// changes anything, when the configuration names a workflow Jira does not have.
func TestAccWorkflowSchemeResource_updateUnknownWorkflow(t *testing.T) {
	state := newInUseSchemeServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: inUseSchemeConfig("Old Workflow", "Old Workflow"),
			},
			{
				Config:      inUseSchemeConfig("Old Workflow", "Missing Workflow"),
				ExpectError: regexp.MustCompile(`no workflow in Jira is named "Missing Workflow"`),
			},
			{
				Config:           inUseSchemeConfig("Old Workflow", "Old Workflow"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            checkScheme(state, 0, "Old Workflow", "Old Workflow", nil),
			},
		},
	})
}

// TestAccWorkflowSchemeResource_duplicateStatusMappings refuses two mappings
// for the same status of the same issue type. The plan refuses them when
// their values are known. When one is known only at apply, Terraform
// validates the configuration again then, and the apply stops before Jira
// changes anything.
func TestAccWorkflowSchemeResource_duplicateStatusMappings(t *testing.T) {
	state := newInUseSchemeServer(t)
	// The issue type of the second mapping is known only once terraform_data
	// is created, so the plan cannot compare it.
	const deferred = `
resource "terraform_data" "issue_type" {
  input = "10001"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      inUseSchemeConfig("Old Workflow", "Old Workflow", "10001:3:10000", "10001:3:10002"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Duplicate status mapping.*issue type 10001 in status 3`),
			},
			{
				Config: deferred + inUseSchemeConfig("Old Workflow", "Old Workflow"),
			},
			{
				Config: deferred + inUseSchemeConfig("Old Workflow", "New Workflow",
					"10001:3:10000", "${terraform_data.issue_type.output}:3:10002"),
				ExpectError: regexp.MustCompile(`(?s)Duplicate status mapping.*issue type 10001 in status 3`),
			},
			{
				Config:           deferred + inUseSchemeConfig("Old Workflow", "Old Workflow"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            checkScheme(state, 0, "Old Workflow", "Old Workflow", nil),
			},
		},
	})
}
