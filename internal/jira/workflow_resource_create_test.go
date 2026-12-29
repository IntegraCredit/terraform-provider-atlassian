package jira

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// These tests call the workflow Create method directly.
// They need no Terraform CLI and no TF_ACC, so they run in `make test` and CI.

const createdWorkflowID = "f0b24de5-25e7-4fab-ab94-63d81db6c0c0"

// workflowCreateWire is the POST /rest/api/3/workflows/create body as Jira
// documents it. It is declared here, apart from the provider's own types, so
// the test checks the JSON field names the provider sends.
type workflowCreateWire struct {
	Scope struct {
		Type string `json:"type"`
	} `json:"scope"`
	Statuses []struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		Description     string `json:"description"`
		StatusCategory  string `json:"statusCategory"`
		StatusReference string `json:"statusReference"`
	} `json:"statuses"`
	Workflows []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Statuses    []struct {
			StatusReference string `json:"statusReference"`
		} `json:"statuses"`
		Transitions []struct {
			ID                string `json:"id"`
			Name              string `json:"name"`
			Type              string `json:"type"`
			ToStatusReference string `json:"toStatusReference"`
		} `json:"transitions"`
	} `json:"workflows"`
}

// workflowCreateMock serves the status lookup, the bulk create endpoint and its
// validation, and the bulk read of the created workflow. The legacy
// POST /rest/api/3/workflow answers 405, as Jira Cloud does now. It records
// every request. With failRead, the bulk read answers 400, which the client
// does not retry.
type workflowCreateMock struct {
	mu               sync.Mutex
	statuses         map[string]map[string]interface{}
	validationErrors []map[string]interface{}
	failRead         bool
	requests         []string
	statusQueries    [][]string
	validations      []json.RawMessage
	rawCreates       []json.RawMessage
	createBodies     []workflowCreateWire
	readBodies       []workflowReadRequest
}

func (m *workflowCreateMock) client(t *testing.T) *atlassian.Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.requests = append(m.requests, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflow":
			w.WriteHeader(http.StatusMethodNotAllowed)

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/create/validation":
			var body struct {
				Payload           json.RawMessage `json:"payload"`
				ValidationOptions struct {
					Levels []string `json:"levels"`
				} `json:"validationOptions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !slices.Equal(body.ValidationOptions.Levels, []string{"ERROR", "WARNING"}) {
				t.Errorf("validation levels = %v", body.ValidationOptions.Levels)
			}
			m.validations = append(m.validations, body.Payload)
			errs := m.validationErrors
			if errs == nil {
				errs = []map[string]interface{}{}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{"errors": errs}) //nolint:errcheck

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/statuses":
			ids := r.URL.Query()["id"]
			m.statusQueries = append(m.statusQueries, ids)
			found := []map[string]interface{}{}
			for _, id := range ids {
				if s, ok := m.statuses[id]; ok {
					found = append(found, s)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(found) //nolint:errcheck

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows/create":
			var raw json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var body workflowCreateWire
			if err := json.Unmarshal(raw, &body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.rawCreates = append(m.rawCreates, raw)
			m.createBodies = append(m.createBodies, body)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{ //nolint:errcheck
				"workflows": []interface{}{
					map[string]interface{}{"id": createdWorkflowID, "name": body.Workflows[0].Name},
				},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
			var body workflowReadRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.readBodies = append(m.readBodies, body)
			if m.failRead {
				http.Error(w, "read failed", http.StatusBadRequest)
				return
			}
			if len(m.rawCreates) == 0 || !slices.Equal(body.WorkflowIDs, []string{createdWorkflowID}) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			doc, err := ApplyWorkflowCreate(m.rawCreates[len(m.rawCreates)-1], createdWorkflowID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(doc) //nolint:errcheck

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	client, err := atlassian.NewClient(atlassian.ClientConfig{
		URL:   server.URL,
		User:  "test@test.com",
		Token: "test-token",
	})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client
}

// createWorkflow runs the resource's Create with a plan for the given statuses.
// The plan's transitions are unknown, as when the configuration leaves them out.
func createWorkflow(t *testing.T, r *workflowResource, name, description string, statusIDs []string) resource.CreateResponse {
	t.Helper()
	return createWorkflowWithTransitions(t, r, name, description, statusIDs, types.MapUnknown(workflowTransitionObjectType()))
}

func createWorkflowWithTransitions(t *testing.T, r *workflowResource, name, description string, statusIDs []string, transitions types.Map) resource.CreateResponse {
	t.Helper()
	return runCreate(t, r, plannedWorkflow(t, name, description, statusIDs, transitions))
}

// plannedWorkflow is a create's plan for a workflow with the given statuses
// and transitions, and nothing else configured.
func plannedWorkflow(t *testing.T, name, description string, statusIDs []string, transitions types.Map) workflowResourceModel {
	t.Helper()
	statuses, diags := types.ListValueFrom(context.Background(), types.StringType, statusIDs)
	if diags.HasError() {
		t.Fatalf("building statuses: %v", diags)
	}
	return workflowResourceModel{
		ID:             types.StringUnknown(),
		Name:           types.StringValue(name),
		Description:    types.StringValue(description),
		Statuses:       statuses,
		Transitions:    transitions,
		StatusMappings: types.SetNull(workflowStatusMappingObjectType()),
		// Left out of the configuration, so unknown in a create's plan.
		StatusProperties: types.MapUnknown(statusPropertiesType),
		ChangeSummary:    types.StringNull(),
		Version:          types.ObjectUnknown(workflowVersionAttrTypes),
	}
}

// runCreate runs the resource's Create with the given plan.
func runCreate(t *testing.T, r *workflowResource, model workflowResourceModel) resource.CreateResponse {
	t.Helper()
	ctx := context.Background()

	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	tfType := schemaResp.Schema.Type().TerraformType(ctx)

	plan := tfsdk.Plan{Schema: schemaResp.Schema, Raw: tftypes.NewValue(tfType, nil)}
	if diags := plan.Set(ctx, &model); diags.HasError() {
		t.Fatalf("building plan: %v", diags)
	}

	resp := resource.CreateResponse{
		State: tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(tfType, nil)},
	}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
	return resp
}

// TestWorkflowResourceCreate_UsesBulkCreateAPI creates a workflow from two
// existing statuses. It checks the request Jira gets and the state that results.
func TestWorkflowResourceCreate_UsesBulkCreateAPI(t *testing.T) {
	mock := &workflowCreateMock{statuses: map[string]map[string]interface{}{
		"10000": {"id": "10000", "name": "To Do", "description": "Ready to start", "statusCategory": "TODO"},
		"10001": {"id": "10001", "name": "Doing", "description": "", "statusCategory": "IN_PROGRESS"},
	}}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflow(t, r, "tf-test-workflow", "A test workflow", []string{"10001", "10000"})
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}

	if len(mock.statusQueries) != 1 || !slices.Equal(mock.statusQueries[0], []string{"10001", "10000"}) {
		t.Errorf("status lookups = %v, want one lookup of [10001 10000]", mock.statusQueries)
	}
	if len(mock.createBodies) != 1 {
		t.Fatalf("create calls = %d, want 1", len(mock.createBodies))
	}
	body := mock.createBodies[0]

	if body.Scope.Type != "GLOBAL" {
		t.Errorf("scope.type = %q, want GLOBAL", body.Scope.Type)
	}

	if len(body.Statuses) != 2 {
		t.Fatalf("statuses = %d, want 2", len(body.Statuses))
	}
	doing, todo := body.Statuses[0], body.Statuses[1]
	if doing.ID != "10001" || doing.Name != "Doing" || doing.StatusCategory != "IN_PROGRESS" || doing.StatusReference != "10001" {
		t.Errorf("statuses[0] = %+v, want the unchanged Doing status with reference 10001", doing)
	}
	if todo.ID != "10000" || todo.Name != "To Do" || todo.Description != "Ready to start" ||
		todo.StatusCategory != "TODO" || todo.StatusReference != "10000" {
		t.Errorf("statuses[1] = %+v, want the unchanged To Do status with reference 10000", todo)
	}

	if len(body.Workflows) != 1 {
		t.Fatalf("workflows = %d, want 1", len(body.Workflows))
	}
	wf := body.Workflows[0]
	if wf.Name != "tf-test-workflow" || wf.Description != "A test workflow" {
		t.Errorf("workflow name/description = %q/%q", wf.Name, wf.Description)
	}
	refs := make([]string, len(wf.Statuses))
	for i, s := range wf.Statuses {
		refs[i] = s.StatusReference
	}
	if !slices.Equal(refs, []string{"10001", "10000"}) {
		t.Errorf("workflow status references = %v, want [10001 10000]", refs)
	}
	if len(wf.Transitions) != 1 {
		t.Fatalf("transitions = %d, want 1", len(wf.Transitions))
	}
	if tr := wf.Transitions[0]; tr.Type != "INITIAL" || tr.ToStatusReference != "10001" || tr.ID == "" || tr.Name == "" {
		t.Errorf("transition = %+v, want an INITIAL transition into 10001", tr)
	}

	var got workflowResourceModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("reading state: %v", diags)
	}
	if got.ID.ValueString() != createdWorkflowID {
		t.Errorf("id = %q, want %q", got.ID.ValueString(), createdWorkflowID)
	}
	var gotStatuses []string
	got.Statuses.ElementsAs(context.Background(), &gotStatuses, false)
	if !slices.Equal(gotStatuses, []string{"10001", "10000"}) {
		t.Errorf("state statuses = %v, want [10001 10000]", gotStatuses)
	}

	// The workflow is read back for its transitions and version.
	if len(mock.readBodies) != 1 || !slices.Equal(mock.readBodies[0].WorkflowIDs, []string{createdWorkflowID}) {
		t.Errorf("reads = %+v, want one read of %s", mock.readBodies, createdWorkflowID)
	}
	var transitions map[string]workflowTransitionValue
	if diags := resp.State.GetAttribute(context.Background(), path.Root("transitions"), &transitions); diags.HasError() {
		t.Fatalf("reading transitions: %v", diags)
	}
	if tr, ok := transitions["1"]; len(transitions) != 1 || !ok || tr.Type != "INITIAL" || tr.To == nil || *tr.To != "10001" {
		t.Errorf("state transitions = %+v, want the initial transition into 10001", transitions)
	}
	if got.Version.IsNull() || got.Version.IsUnknown() {
		t.Errorf("state version = %s, want it read back", got.Version)
	}

	// Without transitions too, Jira validates the very request that creates the workflow.
	wantRequests := []string{
		"GET /rest/api/3/statuses", "POST /rest/api/3/workflows/create/validation",
		"POST /rest/api/3/workflows/create", "POST /rest/api/3/workflows",
	}
	if !slices.Equal(mock.requests, wantRequests) {
		t.Fatalf("requests = %v, want %v", mock.requests, wantRequests)
	}
	requireJSONEqual(t, mock.validations[0], string(mock.rawCreates[0]))
}

// TestWorkflowResourceCreate_ReadBackFailureKeepsWorkflow saves the new
// workflow's ID, with the planned values, when Jira made it but the read-back
// fails, so Terraform holds a tainted workflow rather than losing it.
func TestWorkflowResourceCreate_ReadBackFailureKeepsWorkflow(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses, failRead: true}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflow(t, r, "tf-test-workflow", "A test workflow", []string{"10000", "10001"})

	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || errs[0].Summary() != "Error reading created workflow" ||
		!strings.Contains(errs[0].Detail(), "Workflow "+createdWorkflowID+" was created and is tainted") {
		t.Fatalf("errors = %v", errs)
	}
	if len(mock.rawCreates) != 1 {
		t.Fatalf("create calls = %d, want 1", len(mock.rawCreates))
	}

	var got workflowResourceModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("reading state: %v", diags)
	}
	var statuses []string
	got.Statuses.ElementsAs(context.Background(), &statuses, false)
	if got.ID.ValueString() != createdWorkflowID || got.Name.ValueString() != "tf-test-workflow" ||
		!slices.Equal(statuses, []string{"10000", "10001"}) {
		t.Errorf("state = %+v, want the new ID with the planned name and statuses", got)
	}
	// State holds no unknown values: what only Jira knows is null.
	if !got.Version.IsNull() || !got.Transitions.IsNull() {
		t.Errorf("version, transitions = %s, %s; want null", got.Version, got.Transitions)
	}
}

// TestWorkflowResourceCreate_StoredDifferently reports the transitions Jira
// stores differently from the plan. A restrict condition that lists only
// permissionKeys reads back with the other parameters, empty. The workflow is
// created and kept in state with Jira's transitions.
func TestWorkflowResourceCreate_StoredDifferently(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses}
	r := &workflowResource{client: mock.client(t)}

	start := newTransition("Start", "DIRECTED", []string{"10000"}, "10001")
	start.Conditions = conditionsValue(t, &workflowConditionGroup{
		Operation: "ALL",
		Rules: []workflowRuleValue{{
			RuleKey: "system:restrict-issue-transition", Parameters: map[string]string{"permissionKeys": "TRANSITION_ISSUES"},
		}},
	})
	planned, err := workflowTransitionsMapValue(context.Background(), map[string]workflowTransitionValue{
		"1":  newTransition("Create", "INITIAL", []string{}, "10000"),
		"11": start,
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := createWorkflowWithTransitions(t, r, "tf-test-workflow", "", []string{"10000", "10001"}, planned)

	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || errs[0].Summary() != `Jira stores the transitions of workflow "tf-test-workflow" differently` ||
		!strings.Contains(errs[0].Detail(), "Workflow "+createdWorkflowID+" was created") ||
		!strings.Contains(errs[0].Detail(), "\n- transition 11: conditions\n") {
		t.Fatalf("errors = %v", errs)
	}

	var transitions map[string]workflowTransitionValue
	if diags := resp.State.GetAttribute(context.Background(), path.Root("transitions"), &transitions); diags.HasError() {
		t.Fatalf("reading transitions: %v", diags)
	}
	if got := conditionGroupFromObject(transitions["11"].Conditions).Rules[0].Parameters; !maps.Equal(got, restrictParameters("TRANSITION_ISSUES")) {
		t.Errorf("state parameters = %v, want the ones Jira stores", got)
	}
	var id string
	resp.State.GetAttribute(context.Background(), path.Root("id"), &id)
	if id != createdWorkflowID {
		t.Errorf("state id = %q, want %q", id, createdWorkflowID)
	}
}

// createTransitionsStatuses are the statuses the transition tests' mock knows.
var createTransitionsStatuses = map[string]map[string]interface{}{
	"10000": {"id": "10000", "name": "To Do", "description": "Ready to start", "statusCategory": "TODO"},
	"10001": {"id": "10001", "name": "Doing", "description": "", "statusCategory": "IN_PROGRESS"},
	"10002": {"id": "10002", "name": "Done", "description": "", "statusCategory": "DONE"},
	"10003": {"id": "10003", "name": "Canceled", "description": "", "statusCategory": "DONE"},
}

// newTransition is a transition with the schema's empty defaults.
func newTransition(name, transitionType string, from []string, to string) workflowTransitionValue {
	return workflowTransitionValue{
		Name: name, Type: transitionType, From: from, To: strPtr(to), Conditions: noConditions(),
		Validators: []workflowRuleValue{}, Actions: []workflowRuleValue{}, Triggers: []workflowRuleValue{},
		Properties: map[string]string{},
	}
}

// noConditions is a transition's conditions when it has none.
func noConditions() types.Object {
	return types.ObjectNull(conditionGroupObjectType(1).AttrTypes)
}

// conditionsValue is a transition's conditions as a Terraform value. Groups
// and rules left nil get the schema's empty defaults.
func conditionsValue(t *testing.T, g *workflowConditionGroup) types.Object {
	t.Helper()
	var withDefaults func(g workflowConditionGroup) workflowConditionGroup
	withDefaults = func(g workflowConditionGroup) workflowConditionGroup {
		if g.Rules == nil {
			g.Rules = []workflowRuleValue{}
		}
		groups := make([]workflowConditionGroup, len(g.Groups))
		for i, sub := range g.Groups {
			groups[i] = withDefaults(sub)
		}
		g.Groups = groups
		return g
	}
	group := withDefaults(*g)
	value, err := conditionGroupObject(&group, 1)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func restrictRule(permission string) workflowRuleValue {
	return workflowRuleValue{RuleKey: "system:restrict-issue-transition", Parameters: restrictParameters(permission)}
}

// plannedTransitions is a new workflow's transitions: an initial transition
// with a validator, a directed one with three levels of conditions, one from
// two statuses with a post function, a back-edge and a global transition. ID
// 101 checks that the IDs are ordered as numbers.
func plannedTransitions(t *testing.T) types.Map {
	t.Helper()
	create := newTransition("Create", "INITIAL", []string{}, "10000")
	create.Validators = []workflowRuleValue{{RuleKey: "system:check-permission-validator", Parameters: map[string]string{"permissionKey": "CREATE_ISSUES"}}}
	create.Properties = map[string]string{"jira.i18n.title": "common.forms.create"}

	start := newTransition("Start", "DIRECTED", []string{"10000"}, "10001")
	start.Conditions = conditionsValue(t, &workflowConditionGroup{
		Operation: "ALL",
		Rules:     []workflowRuleValue{restrictRule("TRANSITION_ISSUES")},
		Groups: []workflowConditionGroup{{
			Operation: "ANY",
			Rules:     []workflowRuleValue{restrictRule("RESOLVE_ISSUES")},
			Groups:    []workflowConditionGroup{{Operation: "ALL", Rules: []workflowRuleValue{restrictRule("CLOSE_ISSUES")}}},
		}},
	})

	finish := newTransition("Finish", "DIRECTED", []string{"10001", "10000"}, "10002")
	finish.Actions = []workflowRuleValue{{RuleKey: "system:update-field", Parameters: map[string]string{"field": "resolution", "value": "10000", "mode": "replace"}}}

	reopen := newTransition("Reopen", "DIRECTED", []string{"10002"}, "10001")
	reopen.Description = "Back to work"

	value, err := workflowTransitionsMapValue(context.Background(), map[string]workflowTransitionValue{
		"1": create, "11": start, "21": finish, "31": reopen,
		"101": newTransition("Cancel", "GLOBAL", []string{}, "10003"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// wantCreateWithTransitions is the request for plannedTransitions: the
// transitions in ID order with their configured IDs, one link per status a
// directed transition starts from, and rules without IDs, which Jira assigns.
const wantCreateWithTransitions = `{
  "scope": {"type": "GLOBAL"},
  "statuses": [
    {"id": "10000", "name": "To Do", "description": "Ready to start", "statusCategory": "TODO", "statusReference": "10000"},
    {"id": "10001", "name": "Doing", "description": "", "statusCategory": "IN_PROGRESS", "statusReference": "10001"},
    {"id": "10002", "name": "Done", "description": "", "statusCategory": "DONE", "statusReference": "10002"},
    {"id": "10003", "name": "Canceled", "description": "", "statusCategory": "DONE", "statusReference": "10003"}
  ],
  "workflows": [{
    "name": "tf-test-workflow",
    "description": "A test workflow",
    "statuses": [
      {"statusReference": "10000", "properties": {}},
      {"statusReference": "10001", "properties": {}},
      {"statusReference": "10002", "properties": {}},
      {"statusReference": "10003", "properties": {}}
    ],
    "transitions": [
      {
        "id": "1", "name": "Create", "description": "", "type": "INITIAL", "toStatusReference": "10000",
        "links": [],
        "validators": [{"ruleKey": "system:check-permission-validator", "parameters": {"permissionKey": "CREATE_ISSUES"}}],
        "actions": [], "triggers": [],
        "properties": {"jira.i18n.title": "common.forms.create"}
      },
      {
        "id": "11", "name": "Start", "description": "", "type": "DIRECTED", "toStatusReference": "10001",
        "links": [{"fromStatusReference": "10000"}],
        "conditions": {
          "operation": "ALL",
          "conditions": [{"ruleKey": "system:restrict-issue-transition", "parameters": {"accountIds": "", "roleIds": "", "groupIds": "", "permissionKeys": "TRANSITION_ISSUES", "groupCustomFields": "", "allowUserCustomFields": "", "denyUserCustomFields": ""}}],
          "conditionGroups": [{
            "operation": "ANY",
            "conditions": [{"ruleKey": "system:restrict-issue-transition", "parameters": {"accountIds": "", "roleIds": "", "groupIds": "", "permissionKeys": "RESOLVE_ISSUES", "groupCustomFields": "", "allowUserCustomFields": "", "denyUserCustomFields": ""}}],
            "conditionGroups": [{
              "operation": "ALL",
              "conditions": [{"ruleKey": "system:restrict-issue-transition", "parameters": {"accountIds": "", "roleIds": "", "groupIds": "", "permissionKeys": "CLOSE_ISSUES", "groupCustomFields": "", "allowUserCustomFields": "", "denyUserCustomFields": ""}}],
              "conditionGroups": []
            }]
          }]
        },
        "validators": [], "actions": [], "triggers": [], "properties": {}
      },
      {
        "id": "21", "name": "Finish", "description": "", "type": "DIRECTED", "toStatusReference": "10002",
        "links": [{"fromStatusReference": "10000"}, {"fromStatusReference": "10001"}],
        "validators": [],
        "actions": [{"ruleKey": "system:update-field", "parameters": {"field": "resolution", "value": "10000", "mode": "replace"}}],
        "triggers": [], "properties": {}
      },
      {
        "id": "31", "name": "Reopen", "description": "Back to work", "type": "DIRECTED", "toStatusReference": "10001",
        "links": [{"fromStatusReference": "10002"}],
        "validators": [], "actions": [], "triggers": [], "properties": {}
      },
      {
        "id": "101", "name": "Cancel", "description": "", "type": "GLOBAL", "toStatusReference": "10003",
        "links": [],
        "validators": [], "actions": [], "triggers": [], "properties": {}
      }
    ]
  }]
}`

// TestWorkflowResourceCreate_SendsTransitions creates a workflow with its
// transitions in one request, once Jira has validated that same request, and
// saves the transitions Jira read back, which match the plan.
func TestWorkflowResourceCreate_SendsTransitions(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses}
	r := &workflowResource{client: mock.client(t)}
	planned := plannedTransitions(t)

	resp := createWorkflowWithTransitions(t, r, "tf-test-workflow", "A test workflow",
		[]string{"10000", "10001", "10002", "10003"}, planned)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}

	wantRequests := []string{
		"GET /rest/api/3/statuses", "POST /rest/api/3/workflows/create/validation",
		"POST /rest/api/3/workflows/create", "POST /rest/api/3/workflows",
	}
	if !slices.Equal(mock.requests, wantRequests) {
		t.Fatalf("requests = %v, want %v", mock.requests, wantRequests)
	}
	requireJSONEqual(t, mock.rawCreates[0], wantCreateWithTransitions)
	requireJSONEqual(t, mock.validations[0], string(mock.rawCreates[0]))

	ctx := context.Background()
	var got workflowResourceModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("reading state: %v", diags)
	}
	if got.ID.ValueString() != createdWorkflowID {
		t.Errorf("id = %q, want %q", got.ID.ValueString(), createdWorkflowID)
	}
	if !got.Transitions.Equal(planned) {
		t.Errorf("transitions in state differ from the plan\nstate: %v\nplan:  %v", got.Transitions, planned)
	}
	if got.Version.IsNull() || got.Version.IsUnknown() {
		t.Errorf("state version = %s, want it read back", got.Version)
	}
}

// TestWorkflowResourceCreate_ValidationErrorsStop creates nothing when Jira
// finds an error in the request, and passes Jira's warnings on.
func TestWorkflowResourceCreate_ValidationErrorsStop(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses, validationErrors: []map[string]interface{}{
		{"type": "TRANSITION", "code": "TRANSITION_REFERENCES_AN_UNKNOWN_STATUS_REFERENCE", "level": "ERROR",
			"message": "Transition references an unknown status.", "elementReference": map[string]string{"transitionId": "101"}},
		{"type": "STATUS_LAYOUT", "code": "NO_INBOUND_TRANSITIONS_TO_STATUS", "level": "WARNING",
			"message": "This status cannot be reached from the start of the workflow.", "elementReference": map[string]string{"statusReference": "10003"}},
	}}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflowWithTransitions(t, r, "tf-test-workflow", "A test workflow",
		[]string{"10000", "10001", "10002", "10003"}, plannedTransitions(t))

	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || errs[0].Summary() != `Jira rejected the creation of workflow "tf-test-workflow"` ||
		!strings.Contains(errs[0].Detail(), "Nothing was created in Jira") ||
		!strings.Contains(errs[0].Detail(), "transition 101: Transition references an unknown status.") {
		t.Errorf("errors = %v", errs)
	}
	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), "status 10003: This status cannot be reached") {
		t.Errorf("warnings = %v", warnings)
	}
	if len(mock.rawCreates) != 0 {
		t.Errorf("create calls = %d, want 0", len(mock.rawCreates))
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("state = %v, want none", resp.State.Raw)
	}
}

// TestWorkflowResourceCreate_WarningsDoNotStop creates the workflow when Jira
// only warns.
func TestWorkflowResourceCreate_WarningsDoNotStop(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses, validationErrors: []map[string]interface{}{
		{"type": "STATUS_LAYOUT", "code": "NO_INBOUND_TRANSITIONS_TO_STATUS", "level": "WARNING",
			"message": "This status cannot be reached from the start of the workflow."},
	}}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflowWithTransitions(t, r, "tf-test-workflow", "A test workflow",
		[]string{"10000", "10001", "10002", "10003"}, plannedTransitions(t))
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}
	if len(resp.Diagnostics.Warnings()) != 1 || len(mock.rawCreates) != 1 {
		t.Errorf("warnings = %v, creates = %d; want 1 and 1", resp.Diagnostics.Warnings(), len(mock.rawCreates))
	}
}

// TestWorkflowResourceCreate_UnknownStatus stops before creating anything when
// a configured status does not exist.
func TestWorkflowResourceCreate_UnknownStatus(t *testing.T) {
	mock := &workflowCreateMock{statuses: map[string]map[string]interface{}{
		"10000": {"id": "10000", "name": "To Do", "statusCategory": "TODO"},
	}}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflow(t, r, "tf-test-workflow", "", []string{"10000", "99999"})
	if !resp.Diagnostics.HasError() {
		t.Fatal("Create succeeded, want an error for the unknown status")
	}
	if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, `"99999"`) {
		t.Errorf("error detail = %q, want it to name status 99999", detail)
	}
	if len(mock.createBodies) != 0 {
		t.Errorf("create calls = %d, want 0", len(mock.createBodies))
	}
}

// TestWorkflowResourceCreate_BatchesStatusLookups looks up 51 statuses in two
// calls, because GET /rest/api/3/statuses takes at most 50 IDs.
func TestWorkflowResourceCreate_BatchesStatusLookups(t *testing.T) {
	mock := &workflowCreateMock{statuses: map[string]map[string]interface{}{}}
	ids := make([]string, statusLookupBatch+1)
	for i := range ids {
		id := strconv.Itoa(10000 + i)
		ids[i] = id
		mock.statuses[id] = map[string]interface{}{"id": id, "name": "Status " + id, "statusCategory": "TODO"}
	}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflow(t, r, "tf-test-workflow", "", ids)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}

	if len(mock.statusQueries) != 2 || len(mock.statusQueries[0]) != statusLookupBatch || len(mock.statusQueries[1]) != 1 {
		sizes := make([]int, len(mock.statusQueries))
		for i, q := range mock.statusQueries {
			sizes[i] = len(q)
		}
		t.Errorf("status lookup sizes = %v, want [50 1]", sizes)
	}
	if len(mock.createBodies) != 1 || len(mock.createBodies[0].Statuses) != len(ids) {
		t.Errorf("create calls = %d, want 1 with %d statuses", len(mock.createBodies), len(ids))
	}
}
