package jira

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// sentTransitionScreens returns the transitionScreen each transition of an
// update or create request carries, keyed by transition ID. A transition
// without one maps to nil.
func sentTransitionScreens(t *testing.T, body json.RawMessage) map[string]map[string]interface{} {
	t.Helper()
	var req struct {
		Workflows []struct {
			Transitions []struct {
				ID               string                 `json:"id"`
				TransitionScreen map[string]interface{} `json:"transitionScreen"`
			} `json:"transitions"`
		} `json:"workflows"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decoding request: %s", err)
	}
	if len(req.Workflows) != 1 {
		t.Fatalf("request has %d workflows, want 1", len(req.Workflows))
	}
	screens := map[string]map[string]interface{}{}
	for _, tr := range req.Workflows[0].Transitions {
		screens[tr.ID] = tr.TransitionScreen
	}
	return screens
}

func screenRule(id, screenID string) map[string]interface{} {
	rule := map[string]interface{}{
		"ruleKey":    "system:transition-screen",
		"parameters": map[string]interface{}{"screenId": screenID},
	}
	if id != "" {
		rule["id"] = id
	}
	return rule
}

func stateTransitions(t *testing.T, m workflowResourceModel) map[string]workflowTransitionValue {
	t.Helper()
	var transitions map[string]workflowTransitionValue
	if diags := m.Transitions.ElementsAs(context.Background(), &transitions, false); diags.HasError() {
		t.Fatalf("transitions: %v", diags)
	}
	return transitions
}

// TestWorkflowResourceRead_TransitionScreen reads the screen a transition
// shows into its screen_id, and a transition without one as null.
func TestWorkflowResourceRead_TransitionScreen(t *testing.T) {
	_, _, state := newUpdateMock(t)
	var m workflowResourceModel
	if diags := state.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	transitions := stateTransitions(t, m)
	if got := transitions["31"].ScreenID; got == nil || *got != "10050" {
		t.Errorf("transition 31 screen_id = %v, want 10050", got)
	}
	for _, id := range []string{"1", "11", "21"} {
		if got := transitions[id].ScreenID; got != nil {
			t.Errorf("transition %s screen_id = %q, want null", id, *got)
		}
	}
}

// TestWorkflowResource_AppScreenRule reads a screen rule other than
// system:transition-screen, such as an app's, into screen_rule. An update
// sends it back with its ID, whether transitions are set or left out; one
// that leaves screen_rule out removes it, and one that sets screen_id
// replaces it with a Jira screen.
func TestWorkflowResource_AppScreenRule(t *testing.T) {
	doc := strings.Replace(string(updateFixture(t)), `"ruleKey":"system:transition-screen"`,
		`"ruleKey":"app:custom-screen"`, 1)
	if !strings.Contains(doc, "app:custom-screen") {
		t.Fatal("fixture has no transition screen to replace")
	}
	appRule := map[string]interface{}{
		"id":         "a1b2c3d4-0000-4000-8000-000000000031",
		"ruleKey":    "app:custom-screen",
		"parameters": map[string]interface{}{"screenId": "10050"},
	}
	newMock := func(t *testing.T) (*workflowUpdateMock, *workflowResource, tfsdk.State) {
		t.Helper()
		mock := &workflowUpdateMock{t: t, doc: []byte(doc)}
		r := &workflowResource{client: mock.client()}
		read := readWorkflowState(t, r, fixtureWorkflowID, []string{"10000", "3", "10002", "10100"})
		if read.Diagnostics.HasError() {
			t.Fatalf("Read: %v", read.Diagnostics)
		}
		mock.requests = nil
		return mock, r, read.State
	}

	t.Run("read", func(t *testing.T) {
		_, _, state := newMock(t)
		var m workflowResourceModel
		if diags := state.Get(context.Background(), &m); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
		done := stateTransitions(t, m)["31"]
		if done.ScreenID != nil {
			t.Errorf("transition 31 screen_id = %q, want null", *done.ScreenID)
		}
		want := &workflowRuleValue{RuleKey: "app:custom-screen", Parameters: map[string]string{"screenId": "10050"}}
		if !reflect.DeepEqual(done.ScreenRule, want) {
			t.Errorf("transition 31 screen_rule = %+v, want %+v", done.ScreenRule, want)
		}
	})

	for name, tc := range map[string]struct {
		edit func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue
		want map[string]interface{}
	}{
		"kept with transitions left out": {
			edit: func(m *workflowResourceModel, _ map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				return nil
			},
			want: appRule,
		},
		"kept with transitions set": {
			edit: func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				return tr
			},
			want: appRule,
		},
		"removed when screen_rule is left out": {
			edit: func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				done := tr["31"]
				done.ScreenRule = nil
				tr["31"] = done
				return tr
			},
			want: nil,
		},
		"replaced by a Jira screen": {
			edit: func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				done := tr["31"]
				done.ScreenRule = nil
				done.ScreenID = strPtr("10060")
				tr["31"] = done
				return tr
			},
			want: screenRule("", "10060"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			mock, r, state := newMock(t)
			resp := runUpdate(r, state, updatePlan(t, state, tc.edit))
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update: %v", resp.Diagnostics)
			}
			if len(mock.updates) != 1 {
				t.Fatalf("updates = %d, want 1", len(mock.updates))
			}
			if got := sentTransitionScreens(t, mock.updates[0])["31"]; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("transition 31 sent screen %v, want %v", got, tc.want)
			}
		})
	}
}

// TestWorkflowResourceUpdate_KeepsScreenRuleParameters keeps the parameters
// of a live screen rule other than screenId, both when screen_id changes and
// when transitions are left out.
func TestWorkflowResourceUpdate_KeepsScreenRuleParameters(t *testing.T) {
	doc := strings.Replace(string(updateFixture(t)), `"parameters":{"screenId":"10050"}`,
		`"parameters":{"note":"kept","screenId":"10050"}`, 1)
	if !strings.Contains(doc, `"note":"kept"`) {
		t.Fatal("fixture has no transition screen to extend")
	}
	rule := func(screenID string) map[string]interface{} {
		return map[string]interface{}{
			"id":         "a1b2c3d4-0000-4000-8000-000000000031",
			"ruleKey":    "system:transition-screen",
			"parameters": map[string]interface{}{"note": "kept", "screenId": screenID},
		}
	}

	for name, tc := range map[string]struct {
		edit func(m *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue
		want map[string]interface{}
	}{
		"screen_id changed": {
			edit: func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				done := tr["31"]
				done.ScreenID = strPtr("10060")
				tr["31"] = done
				return tr
			},
			want: rule("10060"),
		},
		"transitions left out": {
			edit: func(m *workflowResourceModel, _ map[string]workflowTransitionValue) map[string]workflowTransitionValue {
				m.Description = types.StringValue("Changed")
				return nil
			},
			want: rule("10050"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			mock := &workflowUpdateMock{t: t, doc: []byte(doc)}
			r := &workflowResource{client: mock.client()}
			read := readWorkflowState(t, r, fixtureWorkflowID, []string{"10000", "3", "10002", "10100"})
			if read.Diagnostics.HasError() {
				t.Fatalf("Read: %v", read.Diagnostics)
			}
			resp := runUpdate(r, read.State, updatePlan(t, read.State, tc.edit))
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update: %v", resp.Diagnostics)
			}
			if len(mock.updates) != 1 {
				t.Fatalf("updates = %d, want 1", len(mock.updates))
			}
			if got := sentTransitionScreens(t, mock.updates[0])["31"]; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("transition 31 sent screen %v, want %v", got, tc.want)
			}
		})
	}
}

// TestWorkflowResourceUpdate_TransitionScreens sets a screen on a transition
// that has none and changes the screen of one that has one. The changed
// screen keeps the ID of its rule, the new one gets none, and a transition
// without screen_id sends no screen.
func TestWorkflowResourceUpdate_TransitionScreens(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	plan := updatePlan(t, state, func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
		done := tr["31"]
		done.ScreenID = strPtr("10060")
		tr["31"] = done
		review := tr["21"]
		review.ScreenID = strPtr("10050")
		tr["21"] = review
		return tr
	})

	resp := runUpdate(r, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(mock.updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(mock.updates))
	}

	want := map[string]map[string]interface{}{
		"1":  nil,
		"11": nil,
		"21": screenRule("", "10050"),
		"31": screenRule("a1b2c3d4-0000-4000-8000-000000000031", "10060"),
	}
	if got := sentTransitionScreens(t, mock.updates[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("transition screens sent = %v, want %v", got, want)
	}

	var got, planned workflowResourceModel
	resp.State.Get(context.Background(), &got)
	plan.Get(context.Background(), &planned)
	if !got.Transitions.Equal(planned.Transitions) {
		t.Errorf("transitions in state differ from the plan\nstate: %v\nplan:  %v", got.Transitions, planned.Transitions)
	}
}

// TestWorkflowResourceUpdate_RemovesTransitionScreen removes the screen of a
// transition whose screen_id the configuration leaves out.
func TestWorkflowResourceUpdate_RemovesTransitionScreen(t *testing.T) {
	mock, r, state := newUpdateMock(t)
	plan := updatePlan(t, state, func(_ *workflowResourceModel, tr map[string]workflowTransitionValue) map[string]workflowTransitionValue {
		done := tr["31"]
		done.ScreenID = nil
		tr["31"] = done
		return tr
	})

	resp := runUpdate(r, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	if len(mock.updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(mock.updates))
	}
	if got := sentTransitionScreens(t, mock.updates[0])["31"]; got != nil {
		t.Errorf("transition 31 sent screen %v, want none", got)
	}

	var got workflowResourceModel
	resp.State.Get(context.Background(), &got)
	if screen := stateTransitions(t, got)["31"].ScreenID; screen != nil {
		t.Errorf("transition 31 screen_id in state = %q, want null", *screen)
	}
}
