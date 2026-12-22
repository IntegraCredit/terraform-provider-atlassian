package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// These tests call the project workflow scheme resource's Update directly
// against a mock of the reads a switch needs and of the switch itself. They
// need no Terraform CLI and no TF_ACC, so they run in `make test` and CI.

const switchProjectID = "10400"

// switchWorkflowStatuses are the statuses of the mock's workflows: full has
// Review, short does not, and tiny has neither Review nor In Progress. Jira's
// own workflow has the same statuses as short.
var switchWorkflowStatuses = map[string][]string{
	"wf-full":  {"10000", "3", "10100", "10001"},
	"wf-short": {"10000", "3", "10001"},
	"wf-tiny":  {"10000", "10001"},
	"wf-jira":  {"10000", "3", "10001"},
}

var switchWorkflowNames = map[string]string{
	"wf-full": "Full", "wf-short": "Short", "wf-tiny": "Tiny", "wf-jira": "jira",
}

var switchStatusNames = map[string]string{"10000": "To Do", "3": "In Progress", "10001": "Done", "10100": "Review"}

// switchScheme is a workflow scheme as Jira's bulk workflow scheme read returns it.
func switchScheme(id, defaultWorkflow string, mappings map[string]string) map[string]interface{} {
	associations := []map[string]interface{}{}
	for _, workflow := range slices.Sorted(func(yield func(string) bool) {
		seen := map[string]bool{}
		for _, wf := range mappings {
			if !seen[wf] {
				seen[wf] = true
				if !yield(wf) {
					return
				}
			}
		}
	}) {
		var issueTypes []string
		for it, wf := range mappings {
			if wf == workflow {
				issueTypes = append(issueTypes, it)
			}
		}
		slices.Sort(issueTypes)
		associations = append(associations, map[string]interface{}{
			"issueTypeIds": issueTypes,
			"workflow":     map[string]string{"id": workflow, "name": switchWorkflowNames[workflow]},
		})
	}
	return map[string]interface{}{
		"id": id, "name": "Scheme " + id, "version": map[string]interface{}{"id": "v-" + id, "versionNumber": 1},
		"defaultWorkflow":        map[string]string{"id": defaultWorkflow, "name": switchWorkflowNames[defaultWorkflow]},
		"workflowsForIssueTypes": associations,
		"scope":                  map[string]string{"type": "GLOBAL"},
	}
}

// switchMock serves a project that uses the current scheme, or Jira's
// default scheme when current is nil, and the target scheme 10200. Its
// issue types are 10001, 10002 and 10003.
type switchMock struct {
	t            *testing.T
	mu           sync.Mutex
	current      map[string]interface{}
	switchStatus int
	requests     []string
	workflowRead []workflowReadRequest
	switches     []json.RawMessage
}

func newSwitchMock(t *testing.T) *switchMock {
	return &switchMock{
		t:            t,
		current:      switchScheme("10100", "wf-full", map[string]string{"10003": "wf-tiny"}),
		switchStatus: http.StatusSeeOther,
	}
}

func (m *switchMock) client() *atlassian.Client {
	m.t.Helper()
	target := switchScheme("10200", "wf-short", map[string]string{"10003": "wf-tiny"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.requests = append(m.requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflowscheme/read":
			var body map[string][]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			switch {
			case slices.Equal(body["projectIds"], []string{switchProjectID}) && len(body) == 1:
				if m.current == nil {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				json.NewEncoder(w).Encode([]interface{}{m.current}) //nolint:errcheck
			case slices.Equal(body["workflowSchemeIds"], []string{"10200"}) && len(body) == 1:
				json.NewEncoder(w).Encode([]interface{}{target}) //nolint:errcheck
			default:
				m.t.Errorf("unexpected workflow scheme read %v", body)
				w.WriteHeader(http.StatusNotFound)
			}

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issuetype/project":
			if got := r.URL.Query().Get("projectId"); got != switchProjectID {
				m.t.Errorf("issue types asked for project %q", got)
			}
			json.NewEncoder(w).Encode([]map[string]string{{"id": "10001"}, {"id": "10002"}, {"id": "10003"}}) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
			var body workflowReadRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.workflowRead = append(m.workflowRead, body)
			workflows := []map[string]interface{}{}
			used := map[string]bool{}
			for id, name := range switchWorkflowNames {
				if !slices.Contains(body.WorkflowIDs, id) && !slices.Contains(body.WorkflowNames, name) {
					continue
				}
				statuses := []map[string]interface{}{}
				for _, s := range switchWorkflowStatuses[id] {
					statuses = append(statuses, map[string]interface{}{"statusReference": s, "properties": map[string]string{}})
					used[s] = true
				}
				workflows = append(workflows, map[string]interface{}{"id": id, "name": name, "statuses": statuses, "transitions": []interface{}{}})
			}
			statuses := []map[string]string{}
			for _, s := range slices.Sorted(func(yield func(string) bool) {
				for s := range used {
					if !yield(s) {
						return
					}
				}
			}) {
				statuses = append(statuses, map[string]string{"id": s, "name": switchStatusNames[s], "statusReference": s})
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"workflows": workflows, "statuses": statuses}) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflowscheme/project/switch":
			var body json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.switches = append(m.switches, body)
			if m.switchStatus != http.StatusSeeOther {
				w.WriteHeader(m.switchStatus)
				w.Write([]byte(`{"errorMessages":["The switch was refused"]}`)) //nolint:errcheck
				return
			}
			w.Header().Set("Location", "http://"+r.Host+"/rest/api/3/task/10010")
			w.WriteHeader(http.StatusSeeOther)

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/10010":
			json.NewEncoder(w).Encode(map[string]string{"status": "COMPLETE"}) //nolint:errcheck

		default:
			m.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	m.t.Cleanup(server.Close)

	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: server.URL, User: "test@test.com", Token: "test-token"})
	if err != nil {
		m.t.Fatalf("creating client: %s", err)
	}
	return client
}

// linkValues builds the resource's state or plan for the project, the scheme
// and the status mappings.
func linkValues(t *testing.T, schemeID string, mappings ...workflowSchemeStatusMapping) (tfsdk.Plan, tfsdk.State) {
	t.Helper()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	(&projectWorkflowSchemeResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	objectType := types.ObjectType{AttrTypes: map[string]attr.Type{
		"issue_type_id": types.StringType, "old_status_id": types.StringType, "new_status_id": types.StringType,
	}}
	set := types.SetNull(objectType)
	if len(mappings) > 0 {
		var diags diag.Diagnostics
		set, diags = types.SetValueFrom(ctx, objectType, mappings)
		if diags.HasError() {
			t.Fatalf("status_mappings: %v", diags)
		}
	}
	model := projectWorkflowSchemeResourceModel{
		ProjectID:        types.StringValue(switchProjectID),
		WorkflowSchemeID: types.StringValue(schemeID),
		StatusMappings:   set,
	}
	tfType := schemaResp.Schema.Type().TerraformType(ctx)
	plan := tfsdk.Plan{Schema: schemaResp.Schema, Raw: tftypes.NewValue(tfType, nil)}
	if diags := plan.Set(ctx, &model); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	return plan, tfsdk.State{Schema: schemaResp.Schema, Raw: plan.Raw.Copy()}
}

// runSwitch updates the association from scheme 10100 to the planned one.
func runSwitch(m *switchMock, plan tfsdk.Plan) resource.UpdateResponse {
	_, state := linkValues(m.t, "10100")
	r := &projectWorkflowSchemeResource{client: m.client()}
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: state.Schema, Raw: plan.Raw.Copy()}}
	r.Update(context.Background(), resource.UpdateRequest{
		Plan: plan, State: state, Config: tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw.Copy()},
	}, &resp)
	return resp
}

func reviewTo(issueTypeID, newStatusID string) workflowSchemeStatusMapping {
	return workflowSchemeStatusMapping{IssueTypeID: issueTypeID, OldStatusID: "10100", NewStatusID: newStatusID}
}

// TestProjectWorkflowSchemeSwitch_MappingsNeeded stops a switch that gives an
// issue type a workflow without a status its old one has, when no entry maps
// the status, and names it. Issue type 10003 keeps its workflow and needs none.
func TestProjectWorkflowSchemeSwitch_MappingsNeeded(t *testing.T) {
	m := newSwitchMock(t)
	plan, _ := linkValues(t, "10200", reviewTo("10001", "3"))

	resp := runSwitch(m, plan)
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || errs[0].Summary() != "Status mappings needed" {
		t.Fatalf("errors = %v", errs)
	}
	if detail := errs[0].Detail(); !strings.Contains(detail, "issue type 10002, status 10100 (Review)") ||
		!strings.Contains(detail, "Nothing was changed in Jira.") ||
		strings.Contains(detail, "issue type 10001") || strings.Contains(detail, "issue type 10003") {
		t.Errorf("detail = %s", detail)
	}
	if len(m.switches) != 0 {
		t.Errorf("switches = %d, want 0", len(m.switches))
	}
}

// TestProjectWorkflowSchemeSwitch_SendsMappings switches the project with the
// mappings it needs, waits for Jira's task, and warns about an entry it did
// not need.
func TestProjectWorkflowSchemeSwitch_SendsMappings(t *testing.T) {
	m := newSwitchMock(t)
	unneeded := workflowSchemeStatusMapping{IssueTypeID: "10003", OldStatusID: "3", NewStatusID: "10000"}
	plan, _ := linkValues(t, "10200", reviewTo("10001", "3"), reviewTo("10002", "10000"), unneeded)

	resp := runSwitch(m, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(m.switches) != 1 {
		t.Fatalf("switches = %d, want 1", len(m.switches))
	}
	requireJSONEqual(t, m.switches[0], `{
  "projectId": "10400",
  "targetSchemeId": "10200",
  "mappingsByIssueTypeOverride": [
    {"issueTypeId": "10001", "statusMappings": [{"oldStatusId": "10100", "newStatusId": "3"}]},
    {"issueTypeId": "10002", "statusMappings": [{"oldStatusId": "10100", "newStatusId": "10000"}]}
  ]
}`)
	if !slices.Contains(m.requests, "GET /rest/api/3/task/10010") {
		t.Errorf("the task was not read: %v", m.requests)
	}
	// Issue type 10003 keeps wf-tiny, so only the two workflows that change are read.
	if len(m.workflowRead) != 1 || !reflect.DeepEqual(m.workflowRead[0], workflowReadRequest{WorkflowIDs: []string{"wf-full", "wf-short"}}) {
		t.Errorf("workflow reads = %+v", m.workflowRead)
	}
	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), "issue type 10003, status 3") {
		t.Errorf("warnings = %v", warnings)
	}
	var model projectWorkflowSchemeResourceModel
	if diags := resp.State.Get(context.Background(), &model); diags.HasError() || model.WorkflowSchemeID.ValueString() != "10200" {
		t.Errorf("state scheme = %s (%v)", model.WorkflowSchemeID, diags)
	}
}

// TestProjectWorkflowSchemeSwitch_FromDefaultScheme switches a project that
// has no scheme of its own, so its issue types have Jira's workflow, read by
// name. Short has all of its statuses, so only issue type 10003, which gets
// Tiny, needs a mapping.
func TestProjectWorkflowSchemeSwitch_FromDefaultScheme(t *testing.T) {
	m := newSwitchMock(t)
	m.current = nil
	plan, _ := linkValues(t, "10200", workflowSchemeStatusMapping{IssueTypeID: "10003", OldStatusID: "3", NewStatusID: "10000"})

	resp := runSwitch(m, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(m.workflowRead) != 1 || !reflect.DeepEqual(m.workflowRead[0],
		workflowReadRequest{WorkflowIDs: []string{"wf-short", "wf-tiny"}, WorkflowNames: []string{"jira"}}) {
		t.Errorf("workflow reads = %+v", m.workflowRead)
	}
	if len(m.switches) != 1 {
		t.Fatalf("switches = %d, want 1", len(m.switches))
	}
	requireJSONEqual(t, m.switches[0], `{
  "projectId": "10400",
  "targetSchemeId": "10200",
  "mappingsByIssueTypeOverride": [
    {"issueTypeId": "10003", "statusMappings": [{"oldStatusId": "3", "newStatusId": "10000"}]}
  ]
}`)
}

// TestProjectWorkflowSchemeSwitch_NoMappingsNeeded switches a project whose
// issue types keep every status they have, and sends no mappings.
func TestProjectWorkflowSchemeSwitch_NoMappingsNeeded(t *testing.T) {
	m := newSwitchMock(t)
	m.current = switchScheme("10100", "wf-short", map[string]string{"10003": "wf-tiny"})
	plan, _ := linkValues(t, "10200")

	resp := runSwitch(m, plan)
	if resp.Diagnostics.HasError() || len(resp.Diagnostics.Warnings()) > 0 {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	// No issue type's workflow changes, so no workflow is read.
	if len(m.workflowRead) != 0 {
		t.Errorf("workflow reads = %+v", m.workflowRead)
	}
	if len(m.switches) != 1 {
		t.Fatalf("switches = %d, want 1", len(m.switches))
	}
	requireJSONEqual(t, m.switches[0], `{"projectId": "10400", "targetSchemeId": "10200"}`)
}

// TestProjectWorkflowSchemeSwitch_Refused reports Jira's refusal.
func TestProjectWorkflowSchemeSwitch_Refused(t *testing.T) {
	m := newSwitchMock(t)
	m.switchStatus = http.StatusConflict
	plan, _ := linkValues(t, "10200", reviewTo("10001", "3"), reviewTo("10002", "3"))

	resp := runSwitch(m, plan)
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Detail(), "the switch was refused (HTTP 409)") {
		t.Fatalf("errors = %v", errs)
	}
}

// TestProjectWorkflowSchemeSwitch_MappingsAloneChangeNothing saves a change to
// status_mappings alone without calling Jira.
func TestProjectWorkflowSchemeSwitch_MappingsAloneChangeNothing(t *testing.T) {
	m := newSwitchMock(t)
	plan, _ := linkValues(t, "10100", reviewTo("10001", "3"))

	resp := runSwitch(m, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(m.requests) != 0 {
		t.Errorf("requests = %v, want none", m.requests)
	}
	if !resp.State.Raw.Equal(plan.Raw) {
		t.Errorf("state differs from the plan")
	}
}

// TestProjectWorkflowSchemeValidateConfig_DuplicateMapping refuses two entries
// for the same status of the same issue type.
func TestProjectWorkflowSchemeValidateConfig_DuplicateMapping(t *testing.T) {
	for name, tc := range map[string]struct {
		mappings []workflowSchemeStatusMapping
		want     int
	}{
		"duplicate":          {[]workflowSchemeStatusMapping{reviewTo("10001", "3"), reviewTo("10001", "10000")}, 1},
		"other issue type":   {[]workflowSchemeStatusMapping{reviewTo("10001", "3"), reviewTo("10002", "10000")}, 0},
		"no status mappings": {nil, 0},
		"one status mapping": {[]workflowSchemeStatusMapping{reviewTo("10001", "3")}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			plan, _ := linkValues(t, "10200", tc.mappings...)
			var resp resource.ValidateConfigResponse
			(&projectWorkflowSchemeResource{}).ValidateConfig(context.Background(), resource.ValidateConfigRequest{
				Config: tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw},
			}, &resp)
			if got := len(resp.Diagnostics.Errors()); got != tc.want {
				t.Errorf("errors = %v, want %d", resp.Diagnostics, tc.want)
			}
		})
	}
}
