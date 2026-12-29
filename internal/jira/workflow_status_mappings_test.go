package jira

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// These tests cover an update that removes status 10100 (Review) from the
// update fixture, with the mock of workflow_resource_update_test.go.

// statusMappingSet returns status_mappings with the given entries, or null
// for none.
func statusMappingSet(t *testing.T, mappings ...workflowStatusMappingValue) types.Set {
	t.Helper()
	if len(mappings) == 0 {
		return types.SetNull(workflowStatusMappingObjectType())
	}
	set, diags := types.SetValueFrom(context.Background(), workflowStatusMappingObjectType(), mappings)
	if diags.HasError() {
		t.Fatalf("status_mappings: %v", diags)
	}
	return set
}

// removeReview plans the update that removes status 10100 and the
// transitions into and out of it, with the given status mappings.
func removeReview(t *testing.T, mappings ...workflowStatusMappingValue) func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
	return func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
		setStatuses(t, m, "10000", "3", "10002")
		m.StatusMappings = statusMappingSet(t, mappings...)
		delete(tr, "21")
		done := tr["31"]
		done.From = []string{"10000", "3"}
		tr["31"] = done
		return tr
	}
}

// updateMappings is the status mapping part of an update request, with the
// IDs of the statuses it lists.
type updateMappings struct {
	Statuses []struct {
		ID string `json:"id"`
	} `json:"statuses"`
	Workflows []struct {
		DefaultStatusMappings []workflowStatusMigrationAPI `json:"defaultStatusMappings"`
		StatusMappings        []workflowStatusMappingAPI   `json:"statusMappings"`
	} `json:"workflows"`
}

func decodeUpdateMappings(t *testing.T, raw json.RawMessage) updateMappings {
	t.Helper()
	var got updateMappings
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Workflows) != 1 {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return got
}

func usageRequests(requests []string) []string {
	var found []string
	for _, r := range requests {
		if strings.HasSuffix(r, "Usages") {
			found = append(found, r)
		}
	}
	return found
}

// TestWorkflowResourceUpdate_StatusMappingsNeeded stops an update that
// removes a status from a workflow in use when no entry maps it, and names
// the status.
func TestWorkflowResourceUpdate_StatusMappingsNeeded(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	mock.projectUsages = map[string][]string{"10124": {"10001"}}

	resp := runUpdate(r, state, updatePlan(t, state, removeReview(t)))
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want one", errs)
	}
	if errs[0].Summary() != "Status mappings needed" ||
		!strings.Contains(errs[0].Detail(), "10100 (Review)") ||
		!strings.Contains(errs[0].Detail(), "We expected project IDs 10124") {
		t.Errorf("error = %s: %s", errs[0].Summary(), errs[0].Detail())
	}
	if withPath, ok := errs[0].(interface{ Path() path.Path }); !ok || !withPath.Path().Equal(path.Root("status_mappings")) {
		t.Errorf("error is not on status_mappings: %v", errs[0])
	}
	if len(mock.updates) != 0 || len(mock.validations) != 1 {
		t.Errorf("updates = %d, validations = %d; want 0 and 1", len(mock.updates), len(mock.validations))
	}
	if got := usageRequests(mock.requests); len(got) != 0 {
		t.Errorf("usage requests = %v, want none", got)
	}
}

// statusIDs returns the IDs of the statuses an update request lists.
func (u updateMappings) statusIDs() []string {
	ids := make([]string, len(u.Statuses))
	for i, s := range u.Statuses {
		ids[i] = s.ID
	}
	return ids
}

// TestWorkflowResourceUpdate_SendsStatusMappings sends the mapping for the
// removed status to every project and issue type that uses the workflow, and
// as the workflow's default, once Jira asks for mappings, with the removed
// status among the request's statuses. An entry for a status the update keeps
// is not sent, with a warning.
func TestWorkflowResourceUpdate_SendsStatusMappings(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	mock.projectUsages = map[string][]string{"10200": {"10001", "10003"}, "10124": {"10002"}}

	review := workflowStatusMappingValue{OldStatusID: "10100", NewStatusID: "3"}
	kept := workflowStatusMappingValue{OldStatusID: "10002", NewStatusID: "3"}
	resp := runUpdate(r, state, updatePlan(t, state, removeReview(t, review, kept)))
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}

	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || warnings[0].Summary() != "Status mappings not needed" ||
		!strings.Contains(warnings[0].Detail(), "10002 → 3") || strings.Contains(warnings[0].Detail(), "10100") {
		t.Errorf("warnings = %v", warnings)
	}

	if len(mock.validations) != 2 || len(mock.updates) != 1 {
		t.Fatalf("validations = %d, updates = %d; want 2 and 1", len(mock.validations), len(mock.updates))
	}
	first := decodeUpdateMappings(t, mock.validations[0])
	if first.Workflows[0].StatusMappings != nil || first.Workflows[0].DefaultStatusMappings != nil {
		t.Errorf("the first validation sent status mappings: %s", mock.validations[0])
	}
	if got := first.statusIDs(); !slices.Equal(got, []string{"10000", "3", "10002"}) {
		t.Errorf("first validation statuses = %v, want the planned ones", got)
	}
	requireJSONEqual(t, mock.validations[1], string(mock.updates[0]))
	if got := decodeUpdateMappings(t, mock.updates[0]).statusIDs(); !slices.Equal(got, []string{"10000", "3", "10002", "10100"}) {
		t.Errorf("update statuses = %v, want the planned ones and the removed 10100", got)
	}

	migrations := []workflowStatusMigrationAPI{{OldStatusReference: "10100", NewStatusReference: "3"}}
	got := decodeUpdateMappings(t, mock.updates[0]).Workflows[0]
	if !reflect.DeepEqual(got.DefaultStatusMappings, migrations) {
		t.Errorf("defaultStatusMappings = %+v", got.DefaultStatusMappings)
	}
	want := []workflowStatusMappingAPI{
		{ProjectID: "10124", IssueTypeID: "10002", StatusMigrations: migrations},
		{ProjectID: "10200", IssueTypeID: "10001", StatusMigrations: migrations},
		{ProjectID: "10200", IssueTypeID: "10003", StatusMigrations: migrations},
	}
	if !reflect.DeepEqual(got.StatusMappings, want) {
		t.Errorf("statusMappings = %+v\nwant %+v", got.StatusMappings, want)
	}

	// Two pages of projects, then the issue types of each.
	wantUsages := []string{
		"GET /rest/api/3/workflow/" + fixtureWorkflowID + "/projectUsages",
		"GET /rest/api/3/workflow/" + fixtureWorkflowID + "/projectUsages",
		"GET /rest/api/3/workflow/" + fixtureWorkflowID + "/project/10124/issueTypeUsages",
		"GET /rest/api/3/workflow/" + fixtureWorkflowID + "/project/10200/issueTypeUsages",
	}
	if got := usageRequests(mock.requests); !slices.Equal(got, wantUsages) {
		t.Errorf("usage requests = %v", got)
	}

	var model workflowResourceModel
	if diags := resp.State.Get(context.Background(), &model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if len(model.Statuses.Elements()) != 3 || len(model.StatusMappings.Elements()) != 2 {
		t.Errorf("state has %d statuses and %d status mappings, want 3 and 2",
			len(model.Statuses.Elements()), len(model.StatusMappings.Elements()))
	}
}

// TestWorkflowResourceUpdate_StatusMappingToRemovedStatus stops an update
// whose mapping moves issues to a status the workflow will not have.
func TestWorkflowResourceUpdate_StatusMappingToRemovedStatus(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	mock.projectUsages = map[string][]string{"10124": {"10001"}}

	plan := updatePlan(t, state, removeReview(t, workflowStatusMappingValue{OldStatusID: "10100", NewStatusID: "10200"}))
	resp := runUpdate(r, state, plan)
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || errs[0].Summary() != "Invalid status mapping" || !strings.Contains(errs[0].Detail(), "10100 → 10200") {
		t.Fatalf("errors = %v", errs)
	}
	if len(mock.updates) != 0 {
		t.Errorf("updates = %d, want 0", len(mock.updates))
	}
}

// TestWorkflowResourceUpdate_StatusMappingsNotNeeded sends no mappings when
// no project uses the workflow, and warns about the configured ones.
func TestWorkflowResourceUpdate_StatusMappingsNotNeeded(t *testing.T) {
	mock, r, state := newUpdateMock(t)

	plan := updatePlan(t, state, removeReview(t, workflowStatusMappingValue{OldStatusID: "10100", NewStatusID: "3"}))
	resp := runUpdate(r, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || warnings[0].Summary() != "Status mappings not needed" ||
		!strings.Contains(warnings[0].Detail(), "10100 → 3") {
		t.Errorf("warnings = %v", warnings)
	}
	if len(mock.updates) != 1 || strings.Contains(string(mock.updates[0]), "tatusMappings") {
		t.Errorf("updates = %d, want one without status mappings: %s", len(mock.updates), mock.updates)
	}
	if got := usageRequests(mock.requests); len(got) != 0 {
		t.Errorf("usage requests = %v, want none", got)
	}
}

// TestWorkflowResourceUpdate_StatusMappingsAloneChangeNothing saves a change
// to status_mappings alone without calling Jira, and keeps the version.
func TestWorkflowResourceUpdate_StatusMappingsAloneChangeNothing(t *testing.T) {
	mock, r, state := newUpdateMock(t)

	var model workflowResourceModel
	if diags := state.Get(context.Background(), &model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	model.StatusMappings = statusMappingSet(t, workflowStatusMappingValue{OldStatusID: "10100", NewStatusID: "3"})
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw.Copy()}
	if diags := plan.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}

	resp := runUpdate(r, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(mock.requests) != 0 {
		t.Errorf("requests = %v, want none", mock.requests)
	}
	if !resp.State.Raw.Equal(plan.Raw) {
		t.Errorf("state differs from the plan")
	}
}

// TestWorkflowResourceValidateConfig_StatusMappings checks the entries
// against each other and against the statuses, when they are known.
func TestWorkflowResourceValidateConfig_StatusMappings(t *testing.T) {
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	(&workflowResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	m := func(oldID, newID string) workflowStatusMappingValue {
		return workflowStatusMappingValue{OldStatusID: oldID, NewStatusID: newID}
	}
	known := []string{"10000", "3"}
	tests := []struct {
		name     string
		statuses []string // nil: one status is unknown
		mappings []workflowStatusMappingValue
		want     []string // error summaries
	}{
		{name: "valid", statuses: known, mappings: []workflowStatusMappingValue{m("10100", "3")}},
		{name: "duplicate", statuses: known, mappings: []workflowStatusMappingValue{m("10100", "3"), m("10100", "10000")},
			want: []string{"Duplicate status mapping"}},
		{name: "same status", statuses: known, mappings: []workflowStatusMappingValue{m("3", "3")},
			want: []string{"Invalid status mapping"}},
		{name: "not a status of the workflow", statuses: known, mappings: []workflowStatusMappingValue{m("10100", "10200")},
			want: []string{"Invalid status mapping"}},
		{name: "statuses not known", mappings: []workflowStatusMappingValue{m("10100", "10200")}},
		{name: "none", statuses: known},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var statuses types.List
			if tc.statuses != nil {
				statuses, _ = types.ListValueFrom(ctx, types.StringType, tc.statuses)
			} else {
				statuses, _ = types.ListValue(types.StringType, []attr.Value{types.StringValue("10000"), types.StringUnknown()})
			}
			model := workflowResourceModel{
				ID:               types.StringNull(),
				Name:             types.StringValue("w"),
				Description:      types.StringNull(),
				Statuses:         statuses,
				Transitions:      types.MapNull(workflowTransitionObjectType()),
				StatusMappings:   statusMappingSet(t, tc.mappings...),
				StatusProperties: types.MapNull(statusPropertiesType),
				ChangeSummary:    types.StringNull(),
				Version:          types.ObjectNull(workflowVersionAttrTypes),
			}
			plan := tfsdk.Plan{Schema: schemaResp.Schema}
			if diags := plan.Set(ctx, &model); diags.HasError() {
				t.Fatalf("config: %v", diags)
			}
			var resp resource.ValidateConfigResponse
			(&workflowResource{}).ValidateConfig(ctx, resource.ValidateConfigRequest{
				Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw},
			}, &resp)

			var got []string
			for _, d := range resp.Diagnostics.Errors() {
				got = append(got, d.Summary())
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors = %v, want %v", resp.Diagnostics, tc.want)
			}
		})
	}
}
