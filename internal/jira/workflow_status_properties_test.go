package jira

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// sentStatusProperties returns the properties each status of a create or
// update request's workflow carries, keyed by status reference.
func sentStatusProperties(t *testing.T, body json.RawMessage) map[string]map[string]string {
	t.Helper()
	var req struct {
		Workflows []struct {
			Statuses []struct {
				StatusReference string            `json:"statusReference"`
				Properties      map[string]string `json:"properties"`
			} `json:"statuses"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decoding request: %s", err)
	}
	if len(req.Workflows) != 1 {
		t.Fatalf("request has %d workflows, want 1", len(req.Workflows))
	}
	properties := map[string]map[string]string{}
	for _, s := range req.Workflows[0].Statuses {
		properties[s.StatusReference] = s.Properties
	}
	return properties
}

func statusPropertiesValue(t *testing.T, properties map[string]map[string]string) types.Map {
	t.Helper()
	value, diags := types.MapValueFrom(context.Background(), statusPropertiesType, properties)
	if diags.HasError() {
		t.Fatalf("status properties: %v", diags)
	}
	return value
}

func stateStatusProperties(t *testing.T, state tfsdk.State) map[string]map[string]string {
	t.Helper()
	var properties map[string]map[string]string
	if diags := state.GetAttribute(context.Background(), path.Root("status_properties"), &properties); diags.HasError() {
		t.Fatalf("status_properties: %v", diags)
	}
	return properties
}

// runUpdateWithConfig runs Update with a configuration that differs from the
// plan by edit, as when the configuration leaves out a computed attribute.
func runUpdateWithConfig(t *testing.T, r *workflowResource, state tfsdk.State, plan tfsdk.Plan, edit func(config *tfsdk.Config)) resource.UpdateResponse {
	t.Helper()
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: state.Schema, Raw: plan.Raw.Copy()}}
	config := tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw.Copy()}
	edit(&config)
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state, Config: config}, &resp)
	return resp
}

func withoutStatusProperties(t *testing.T) func(config *tfsdk.Config) {
	return func(config *tfsdk.Config) {
		// A Config cannot be set, so the change goes through a Plan.
		edited := tfsdk.Plan{Schema: config.Schema, Raw: config.Raw.Copy()}
		if diags := edited.SetAttribute(context.Background(), path.Root("status_properties"),
			types.MapNull(statusPropertiesType)); diags.HasError() {
			t.Fatalf("config: %v", diags)
		}
		config.Raw = edited.Raw
	}
}

// TestWorkflowResourceRead_StatusProperties reads the properties of each
// status by status ID and leaves out a status that has none.
func TestWorkflowResourceRead_StatusProperties(t *testing.T) {
	_, _, state := newUpdateMock(t)
	want := map[string]map[string]string{"3": {"jira.issue.editable": "false"}}
	if got := stateStatusProperties(t, state); !reflect.DeepEqual(got, want) {
		t.Errorf("status_properties = %v, want %v", got, want)
	}
}

// TestWorkflowResourceCreate_StatusProperties sends the configured properties
// with each status, and none for a status the configuration leaves out.
func TestWorkflowResourceCreate_StatusProperties(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses}
	r := &workflowResource{client: mock.client(t)}

	properties := map[string]map[string]string{"10001": {"jira.issue.editable": "false", "approval": "required"}}
	model := plannedWorkflow(t, "tf-test-workflow", "", []string{"10000", "10001"},
		types.MapUnknown(workflowTransitionObjectType()))
	model.StatusProperties = statusPropertiesValue(t, properties)

	resp := runCreate(t, r, model)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}
	sent := sentStatusProperties(t, mock.rawCreates[0])
	want := map[string]map[string]string{"10000": {}, "10001": properties["10001"]}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent properties = %v, want %v", sent, want)
	}
	if got := stateStatusProperties(t, resp.State); !reflect.DeepEqual(got, properties) {
		t.Errorf("state status_properties = %v, want %v", got, properties)
	}
}

// TestWorkflowResourceCreate_StatusPropertiesLeftOut creates statuses without
// properties and saves Jira's, none, in state.
func TestWorkflowResourceCreate_StatusPropertiesLeftOut(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses}
	r := &workflowResource{client: mock.client(t)}

	resp := createWorkflow(t, r, "tf-test-workflow", "", []string{"10000", "10001"})
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create: %v", resp.Diagnostics)
	}
	if got := sentStatusProperties(t, mock.rawCreates[0]); !reflect.DeepEqual(got, map[string]map[string]string{"10000": {}, "10001": {}}) {
		t.Errorf("sent properties = %v, want none", got)
	}
	if got := stateStatusProperties(t, resp.State); got == nil || len(got) != 0 {
		t.Errorf("state status_properties = %#v, want an empty map", got)
	}
}

// TestWorkflowResourceUpdate_StatusProperties keeps the properties Jira holds
// while the configuration leaves status_properties out, and otherwise makes
// them the configured ones, removing the rest.
func TestWorkflowResourceUpdate_StatusProperties(t *testing.T) {
	for name, tc := range map[string]struct {
		properties map[string]map[string]string // nil: left out of the configuration
		want       map[string]map[string]string // by status reference, which an update sets to the ID
	}{
		"left out": {
			want: map[string]map[string]string{"10000": {}, "3": {"jira.issue.editable": "false"}, "10002": {}, "10100": {}},
		},
		"set": {
			properties: map[string]map[string]string{"10000": {"jira.issue.editable": "false"}, "10100": {"approval": "required"}},
			want: map[string]map[string]string{
				"10000": {"jira.issue.editable": "false"}, "3": {}, "10002": {}, "10100": {"approval": "required"},
			},
		},
		"empty": {
			properties: map[string]map[string]string{},
			want:       map[string]map[string]string{"10000": {}, "3": {}, "10002": {}, "10100": {}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			mock, r, state := newUpdateMock(t)
			plan := updatePlan(t, state, func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				if tc.properties != nil {
					m.StatusProperties = statusPropertiesValue(t, tc.properties)
				}
				return tr
			})
			var resp resource.UpdateResponse
			if tc.properties == nil {
				resp = runUpdateWithConfig(t, r, state, plan, withoutStatusProperties(t))
			} else {
				resp = runUpdate(r, state, plan)
			}
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update: %v", resp.Diagnostics)
			}
			if len(mock.updates) != 1 {
				t.Fatalf("updates = %d, want 1", len(mock.updates))
			}
			if got := sentStatusProperties(t, mock.updates[0]); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("sent properties = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestWorkflowResourceUpdate_StatusPropertiesOnly updates the workflow when
// only status_properties changes.
func TestWorkflowResourceUpdate_StatusPropertiesOnly(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	properties := map[string]map[string]string{"3": {"jira.issue.editable": "true"}}
	plan := updatePlan(t, state, func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
		m.StatusProperties = statusPropertiesValue(t, properties)
		return tr
	})
	resp := runUpdate(r, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(mock.updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(mock.updates))
	}
	if got := stateStatusProperties(t, resp.State); !reflect.DeepEqual(got, properties) {
		t.Errorf("state status_properties = %v, want %v", got, properties)
	}
}

// TestWorkflowResourceModifyPlan_StatusProperties keeps unconfigured status
// properties in the plan unless the statuses change, which can drop some.
func TestWorkflowResourceModifyPlan_StatusProperties(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		statuses    []string
		configured  bool
		wantUnknown bool
	}{
		"same statuses":                 {statuses: []string{"10000", "3", "10002", "10100"}},
		"statuses change":               {statuses: []string{"10000", "3", "10002"}, wantUnknown: true},
		"statuses change and it is set": {statuses: []string{"10000", "3", "10002"}, configured: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, r, state := newUpdateMock(t)
			plan := updatePlan(t, state, func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				setStatuses(t, m, tc.statuses...)
				return tr
			})
			config := tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw.Copy()}
			if !tc.configured {
				withoutStatusProperties(t)(&config)
			}
			resp := resource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: plan, State: state, Config: config}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
			}
			var got types.Map
			if diags := resp.Plan.GetAttribute(ctx, path.Root("status_properties"), &got); diags.HasError() {
				t.Fatal(diags)
			}
			if got.IsUnknown() != tc.wantUnknown {
				t.Errorf("status_properties unknown = %v, want %v", got.IsUnknown(), tc.wantUnknown)
			}
		})
	}
}

// TestWorkflowResourceValidateConfig_StatusProperties refuses properties for
// a status the workflow does not have, and skips the check while the
// statuses are not known.
func TestWorkflowResourceValidateConfig_StatusProperties(t *testing.T) {
	ctx := context.Background()
	schemaResp, _ := workflowSchema(t)
	for name, tc := range map[string]struct {
		statuses types.List
		want     []string
	}{
		"status of the workflow": {statuses: stringList(t, "10000", "3")},
		"other status":           {statuses: stringList(t, "10000"), want: []string{"Invalid status properties"}},
		"statuses not known":     {statuses: types.ListUnknown(types.StringType)},
	} {
		t.Run(name, func(t *testing.T) {
			model := workflowResourceModel{
				ID:               types.StringNull(),
				Name:             types.StringValue("w"),
				Description:      types.StringNull(),
				Statuses:         tc.statuses,
				Transitions:      types.MapNull(workflowTransitionObjectType()),
				StatusMappings:   types.SetNull(workflowStatusMappingObjectType()),
				StatusProperties: statusPropertiesValue(t, map[string]map[string]string{"3": {"jira.issue.editable": "false"}}),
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

func stringList(t *testing.T, values ...string) types.List {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), types.StringType, values)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return list
}
