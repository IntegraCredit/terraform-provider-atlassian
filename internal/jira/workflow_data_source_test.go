package jira_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// serveWorkflowBulkRead serves POST /rest/api/3/workflows with respond and
// answers 404 to every other request. It fails the test when a read asks for
// anything but workflowNames [name].
func serveWorkflowBulkRead(t *testing.T, name string, respond func(w http.ResponseWriter)) {
	t.Helper()
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/workflows" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			WorkflowIDs   []string `json:"workflowIds"`
			WorkflowNames []string `json:"workflowNames"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(body.WorkflowIDs) != 0 || !slices.Equal(body.WorkflowNames, []string{name}) {
			t.Errorf("bulk read asked for IDs %v and names %v, want names [%s]", body.WorkflowIDs, body.WorkflowNames, name)
		}
		respond(w)
	}))
	t.Cleanup(mockServer.Close)

	t.Setenv("ATLASSIAN_URL", mockServer.URL)
	t.Setenv("ATLASSIAN_USER", "test@test.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
}

func TestAccWorkflowDataSource_NotFoundByStatus(t *testing.T) {
	serveWorkflowBulkRead(t, "NonExistentWorkflow", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_workflow" "test" { name = "NonExistentWorkflow" }`,
				ExpectError: regexp.MustCompile("Workflow not found"),
			},
		},
	})
}

func TestAccWorkflowDataSource_NotFoundByName(t *testing.T) {
	serveWorkflowBulkRead(t, "NonExistentWorkflow", func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{ //nolint:errcheck
			"statuses": []interface{}{},
			"workflows": []interface{}{map[string]interface{}{
				"id":          "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				"name":        "Some Other Workflow",
				"description": "A different workflow",
				"statuses":    []interface{}{},
				"transitions": []interface{}{},
			}},
		})
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_workflow" "test" { name = "NonExistentWorkflow" }`,
				ExpectError: regexp.MustCompile("Workflow not found"),
			},
		},
	})
}

// TestAccWorkflowDataSource_Read reads a workflow's statuses in Jira's order,
// with status references as status IDs, its status properties, and its
// transitions in the resource's form.
func TestAccWorkflowDataSource_Read(t *testing.T) {
	fixture, err := os.ReadFile("testdata/workflow_bulk_read.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(fixture, &doc); err != nil {
		t.Fatal(err)
	}
	wf := doc["workflows"].([]interface{})[0].(map[string]interface{})
	for _, s := range wf["statuses"].([]interface{}) {
		sm := s.(map[string]interface{})
		if sm["statusReference"] == "3" {
			sm["properties"] = map[string]interface{}{"jira.issue.editable": "false"}
		}
	}
	for _, tr := range wf["transitions"].([]interface{}) {
		tm := tr.(map[string]interface{})
		if tm["id"] == "31" {
			tm["customIssueEventId"] = "10001"
		}
	}
	name := wf["name"].(string)
	serveWorkflowBulkRead(t, name, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(doc) //nolint:errcheck
	})

	ds := "data.atlassian_jira_workflow.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_workflow" "test" { name = "` + name + `" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "id", wf["id"].(string)),
					resource.TestCheckResourceAttr(ds, "description", "Workflow with transitions"),
					resource.TestCheckResourceAttr(ds, "statuses.#", "4"),
					resource.TestCheckResourceAttr(ds, "statuses.0", "10000"),
					resource.TestCheckResourceAttr(ds, "statuses.3", "10100"),
					resource.TestCheckResourceAttr(ds, "status_properties.%", "1"),
					resource.TestCheckResourceAttr(ds, "status_properties.3.jira.issue.editable", "false"),
					resource.TestCheckResourceAttr(ds, "transitions.%", "4"),
					resource.TestCheckResourceAttr(ds, "transitions.21.name", "Request review"),
					resource.TestCheckResourceAttr(ds, "transitions.21.to", "10100"),
					resource.TestCheckResourceAttr(ds, "transitions.21.conditions.operation", "ALL"),
					resource.TestCheckResourceAttr(ds, "transitions.31.custom_issue_event_id", "10001"),
					resource.TestCheckNoResourceAttr(ds, "transitions.21.custom_issue_event_id"),
				),
			},
		},
	})
}
