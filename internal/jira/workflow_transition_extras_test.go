package jira

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// sentTransitionEvents returns the customIssueEventId each transition of an
// update request carries, keyed by transition ID. A transition without one
// maps to nil.
func sentTransitionEvents(t *testing.T, body json.RawMessage) map[string]*string {
	t.Helper()
	var req struct {
		Workflows []struct {
			Transitions []struct {
				ID                 string  `json:"id"`
				CustomIssueEventID *string `json:"customIssueEventId"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decoding request: %s", err)
	}
	events := map[string]*string{}
	for _, tr := range req.Workflows[0].Transitions {
		events[tr.ID] = tr.CustomIssueEventID
	}
	return events
}

func stringOrNil(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// TestWorkflowResourceRead_TransitionEvent reads the event a transition
// fires into custom_issue_event_id, and a transition without one as null.
func TestWorkflowResourceRead_TransitionEvent(t *testing.T) {
	_, _, state := newUpdateMock(t)
	var m workflowResourceModel
	if diags := state.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	transitions := stateTransitions(t, m)
	if got := transitions["31"].CustomIssueEventID; got == nil || *got != "10001" {
		t.Errorf("transition 31 custom_issue_event_id = %s, want 10001", stringOrNil(got))
	}
	for _, id := range []string{"1", "11", "21"} {
		if got := transitions[id].CustomIssueEventID; got != nil {
			t.Errorf("transition %s custom_issue_event_id = %q, want null", id, *got)
		}
	}
}

// TestWorkflowResourceUpdate_TransitionEvents sends the configured events,
// keeps them while transitions are left out, and removes one the
// configuration leaves out.
func TestWorkflowResourceUpdate_TransitionEvents(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue
		want map[string]string // transition ID to event; others have none
	}{
		"set": {
			edit: func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				review := tr["21"]
				review.CustomIssueEventID = strPtr("10002")
				tr["21"] = review
				return tr
			},
			want: map[string]string{"21": "10002", "31": "10001"},
		},
		"removed": {
			edit: func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				done := tr["31"]
				done.CustomIssueEventID = nil
				tr["31"] = done
				return tr
			},
			want: map[string]string{},
		},
		"transitions left out": {
			edit: func(m *workflowResourceModel, _ map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				return nil
			},
			want: map[string]string{"31": "10001"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			mock, r, state := newUpdateMock(t)
			resp := runUpdate(r, state, updatePlan(t, state, tc.edit))
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update: %v", resp.Diagnostics)
			}
			if len(mock.updates) != 1 {
				t.Fatalf("updates = %d, want 1", len(mock.updates))
			}
			for id, got := range sentTransitionEvents(t, mock.updates[0]) {
				want, ok := tc.want[id]
				if (got == nil) == ok || (got != nil && *got != want) {
					t.Errorf("transition %s sent event %s, want %q", id, stringOrNil(got), want)
				}
			}
		})
	}
}

// TestWorkflowResourceUpdate_ChangeSummary sends change_summary with the
// update. A change to change_summary alone calls nothing.
func TestWorkflowResourceUpdate_ChangeSummary(t *testing.T) {
	t.Run("sent", func(t *testing.T) {
		mock, r, state := newUpdateMock(t)
		plan := updatePlan(t, state, func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
			m.Description = types.StringValue("Changed")
			m.ChangeSummary = types.StringValue("Describe the review step")
			return tr
		})
		resp := runUpdate(r, state, plan)
		if resp.Diagnostics.HasError() {
			t.Fatalf("Update: %v", resp.Diagnostics)
		}
		if len(mock.updates) != 1 {
			t.Fatalf("updates = %d, want 1", len(mock.updates))
		}
		var body struct {
			Workflows []struct {
				ChangeSummary string `json:"changeSummary"`
			} `json:"workflows"`
		}
		if err := json.Unmarshal(mock.updates[0], &body); err != nil {
			t.Fatal(err)
		}
		if got := body.Workflows[0].ChangeSummary; got != "Describe the review step" {
			t.Errorf("changeSummary = %q", got)
		}
		var saved string
		resp.State.GetAttribute(context.Background(), path.Root("change_summary"), &saved)
		if saved != "Describe the review step" {
			t.Errorf("state change_summary = %q", saved)
		}
	})

	t.Run("alone", func(t *testing.T) {
		mock, r, state := newUpdateMock(t)
		plan := updatePlan(t, state, func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
			m.ChangeSummary = types.StringValue("Nothing else changes")
			return tr
		})
		resp := runUpdate(r, state, plan)
		if resp.Diagnostics.HasError() {
			t.Fatalf("Update: %v", resp.Diagnostics)
		}
		if len(mock.requests) != 0 {
			t.Errorf("requests = %v, want none", mock.requests)
		}
	})
}

// conditionDepth is the number of levels of a condition group.
func conditionDepth(g *workflowConditionGroup) int {
	depth := 0
	for _, sub := range g.Groups {
		depth = max(depth, conditionDepth(&sub))
	}
	return depth + 1
}

// requestConditionDepth is the number of levels of the conditions of
// transition id in a create or update request.
func requestConditionDepth(t *testing.T, body json.RawMessage, id string) int {
	t.Helper()
	var req struct {
		Workflows []struct {
			Transitions []struct {
				ID         string                 `json:"id"`
				Conditions map[string]interface{} `json:"conditions"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	var depth func(g map[string]interface{}) int
	depth = func(g map[string]interface{}) int {
		deepest := 0
		groups, _ := g["conditionGroups"].([]interface{})
		for _, sub := range groups {
			deepest = max(deepest, depth(sub.(map[string]interface{})))
		}
		return deepest + 1
	}
	for _, tr := range req.Workflows[0].Transitions {
		if tr.ID == id && tr.Conditions != nil {
			return depth(tr.Conditions)
		}
	}
	t.Fatalf("request has no conditions for transition %s", id)
	return 0
}

// TestWorkflowResourceRead_ConditionsFiveLevels reads conditions as deep as
// the schema holds.
func TestWorkflowResourceRead_ConditionsFiveLevels(t *testing.T) {
	mock := &workflowReadMock{t: t, fixture: nestFixtureConditions(t, readFixture(t), 2)}
	r := &workflowResource{client: mock.client()}

	resp := readWorkflowState(t, r, fixtureWorkflowID, nil)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics)
	}
	var transitions map[string]workflowTransitionValue
	if diags := resp.State.GetAttribute(context.Background(), path.Root("transitions"), &transitions); diags.HasError() {
		t.Fatal(diags)
	}
	if got := conditionDepth(conditionGroupFromObject(transitions["21"].Conditions)); got != 5 {
		t.Errorf("conditions depth = %d, want 5", got)
	}
}

// TestWorkflowResourceCreate_ConditionsFiveLevels sends all five levels.
func TestWorkflowResourceCreate_ConditionsFiveLevels(t *testing.T) {
	mock := &workflowCreateMock{statuses: createTransitionsStatuses}
	r := &workflowResource{client: mock.client(t)}

	group := &workflowConditionGroup{Operation: "ALL", Rules: []workflowRuleValue{restrictRule("CLOSE_ISSUES")}}
	for range 4 {
		group = &workflowConditionGroup{Operation: "ANY", Groups: []workflowConditionGroup{*group}}
	}
	start := newTransition("Start", "DIRECTED", []string{"10000"}, "10001")
	start.Conditions = conditionsValue(t, group)
	planned, err := workflowTransitionsMapValue(context.Background(), map[string]workflowTransitionValue{
		"1":  newTransition("Create", "INITIAL", []string{}, "10000"),
		"11": start,
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := createWorkflowWithTransitions(t, r, "tf-test-workflow", "", []string{"10000", "10001"}, planned)
	// Jira fills in the restrict condition's other parameters, so the
	// read-back differs; the request is what this test checks.
	if len(mock.rawCreates) != 1 {
		t.Fatalf("creates = %d, want 1 (%v)", len(mock.rawCreates), resp.Diagnostics)
	}
	if got := requestConditionDepth(t, mock.rawCreates[0], "11"); got != 5 {
		t.Errorf("sent conditions depth = %d, want 5", got)
	}
}
