package jira

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// These tests call the custom field context and options code directly against
// FakeCustomFieldContexts. They need no Terraform CLI and no TF_ACC, so they run in
// `make test` and CI.

const (
	ctxTestFieldID     = "customfield_10100"
	ctxTestFieldPrefix = "/rest/api/3/field/customfield_10100/context"
)

func newCtxTestClient(t *testing.T, fake *FakeCustomFieldContexts) *atlassian.Client {
	t.Helper()
	client, err := atlassian.NewClient(atlassian.ClientConfig{
		URL:   fake.URL(),
		User:  "test@test.com",
		Token: "test-token",
	})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client
}

// opt describes one planned option. A trailing "!" marks it disabled.
func optionsModel(contextID string, opts ...string) *customFieldContextOptionsResourceModel {
	objectType := types.ObjectType{AttrTypes: customFieldContextOptionAttrTypes}
	elements := make([]attr.Value, 0, len(opts))
	for _, o := range opts {
		value, disabled := strings.CutSuffix(o, "!")
		elements = append(elements, types.ObjectValueMust(customFieldContextOptionAttrTypes, map[string]attr.Value{
			"value":    types.StringValue(value),
			"disabled": types.BoolValue(disabled),
		}))
	}
	return &customFieldContextOptionsResourceModel{
		ID:        types.StringUnknown(),
		FieldID:   types.StringValue(ctxTestFieldID),
		ContextID: types.StringValue(contextID),
		Options:   types.ListValueMust(objectType, elements),
		OptionIDs: types.MapUnknown(types.StringType),
	}
}

func fakeOptions(values ...string) []FakeFieldOption {
	options := make([]FakeFieldOption, 0, len(values))
	for _, v := range values {
		value, disabled := strings.CutSuffix(v, "!")
		options = append(options, FakeFieldOption{Value: value, Disabled: disabled})
	}
	return options
}

func applyOptions(t *testing.T, fake *FakeCustomFieldContexts, model *customFieldContextOptionsResourceModel) (bool, diag.Diagnostics) {
	t.Helper()
	r := &customFieldContextOptionsResource{client: newCtxTestClient(t, fake)}
	var diags diag.Diagnostics
	ok := r.apply(context.Background(), model, &diags)
	return ok, diags
}

// writeKinds summarises the writes as "METHOD last-path-segment".
func writeKinds(writes []string) []string {
	kinds := make([]string, 0, len(writes))
	for _, w := range writes {
		method, rest, _ := strings.Cut(w, " ")
		urlPath, _, _ := strings.Cut(rest, " ")
		segments := strings.Split(urlPath, "/")
		kinds = append(kinds, method+" "+segments[len(segments)-1])
	}
	return kinds
}

func TestCustomFieldContextOptionsApply_createsInOrder(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")

	model := optionsModel(contextID, "S", "M", "L")
	ok, diags := applyOptions(t, fake, model)
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}

	if got, want := fake.OptionValues(contextID), []string{"S", "M", "L"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
	// Jira appends new options in the order given, so no move is needed.
	if got, want := writeKinds(fake.Writes()), []string{"POST option"}; !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
	if got := len(model.OptionIDs.Elements()); got != 3 {
		t.Errorf("option_ids has %d entries, want 3", got)
	}
	if got, want := model.ID.ValueString(), ctxTestFieldID+"/"+contextID; got != want {
		t.Errorf("id = %q, want %q", got, want)
	}
}

func TestCustomFieldContextOptionsApply_reordersWithOneMove(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("S", "M", "L")...)
	before := fake.Options(contextID)

	ok, diags := applyOptions(t, fake, optionsModel(contextID, "L", "S", "M"))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}

	writes := fake.Writes()
	if got, want := writeKinds(writes), []string{"PUT move"}; !slices.Equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	wantBody := `{"customFieldOptionIds":["` + before[2].ID + `","` + before[0].ID + `","` + before[1].ID + `"],"position":"First"}`
	if !strings.HasSuffix(writes[0], wantBody) {
		t.Errorf("move = %s, want body %s", writes[0], wantBody)
	}
	if got, want := fake.OptionValues(contextID), []string{"L", "S", "M"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
	// The options kept their IDs.
	for _, o := range fake.Options(contextID) {
		i := slices.IndexFunc(before, func(b FakeFieldOption) bool { return b.ID == o.ID })
		if i < 0 || before[i].Value != o.Value {
			t.Errorf("option %q has a new ID %s", o.Value, o.ID)
		}
	}
}

func TestCustomFieldContextOptionsApply_deletesDisablesAndAdds(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("A", "B", "C")...)

	model := optionsModel(contextID, "C", "B!", "D")
	ok, diags := applyOptions(t, fake, model)
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}

	// Delete A, disable B, add D, then one move puts C before B.
	want := []string{"PUT option", "POST option", "PUT move"}
	if got := writeKinds(fake.Writes()); len(got) != 4 || !strings.HasPrefix(got[0], "DELETE ") || !slices.Equal(got[1:], want) {
		t.Errorf("writes = %q, want a DELETE, then %q", got, want)
	}
	if got, want := fake.OptionValues(contextID), []string{"C", "B (disabled)", "D"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}

	var options []customFieldContextOptionModel
	diags.Append(model.Options.ElementsAs(context.Background(), &options, false)...)
	if diags.HasError() || len(options) != 3 || !options[1].Disabled.ValueBool() {
		t.Errorf("plan options = %v, want B disabled", options)
	}
}

func TestCustomFieldContextOptionsApply_newValueReplacesOption(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("Small")...)

	ok, diags := applyOptions(t, fake, optionsModel(contextID, "S"))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}

	got := writeKinds(fake.Writes())
	if len(got) != 2 || !strings.HasPrefix(got[0], "DELETE ") || got[1] != "POST option" {
		t.Errorf("writes = %q, want a DELETE then a POST", got)
	}
	if got, want := fake.OptionValues(contextID), []string{"S"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
}

func TestCustomFieldContextOptionsApply_noChangesNoWrites(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("S", "M!")...)

	ok, diags := applyOptions(t, fake, optionsModel(contextID, "S", "M!"))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}
	if got := fake.Writes(); len(got) != 0 {
		t.Errorf("writes = %q, want none", got)
	}
}

func TestCustomFieldContextOptionsApply_reportsMismatch(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("A", "B")...)
	fake.IgnoreMoves()

	model := optionsModel(contextID, "B", "A")
	ok, diags := applyOptions(t, fake, model)
	if !ok {
		t.Fatal("apply returned false, want true with Jira's options in the plan")
	}
	if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), "do not match") {
		t.Fatalf("diags = %v, want a mismatch error", diags)
	}

	var options []customFieldContextOptionModel
	diags.Append(model.Options.ElementsAs(context.Background(), &options, false)...)
	if len(options) != 2 || options[0].Value.ValueString() != "A" {
		t.Errorf("plan options = %v, want Jira's order A, B", options)
	}
}

func TestCustomFieldContextOptionsApply_missingContext(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	fake.AddField(ctxTestFieldID, "Size")

	ok, diags := applyOptions(t, fake, optionsModel("99999", "S"))
	if ok {
		t.Fatal("apply returned true for a missing context")
	}
	if !diags.HasError() || diags.Errors()[0].Summary() != "Custom field context not found" {
		t.Errorf("diags = %v, want context not found", diags)
	}
}

func TestCustomFieldContextOptionsApply_leavesCascadingChildren(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Region")
	fake.SetOptions(contextID, FakeFieldOption{ID: "1", Value: "East"}, FakeFieldOption{ID: "2", Value: "NY", Parent: "1"})

	ok, diags := applyOptions(t, fake, optionsModel(contextID, "East"))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}
	if got := fake.Writes(); len(got) != 0 {
		t.Errorf("writes = %q, want none", got)
	}
	if got := len(fake.Options(contextID)); got != 2 {
		t.Errorf("context has %d options, want both levels kept", got)
	}
}

// Jira deletes an option only once it has no second-level options.
func TestCustomFieldContextOptionsApply_deletesSecondLevelFirst(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Region")
	fake.SetOptions(contextID,
		FakeFieldOption{ID: "1", Value: "East"},
		FakeFieldOption{ID: "2", Value: "NY", Parent: "1"},
		FakeFieldOption{ID: "3", Value: "West"},
	)

	ok, diags := applyOptions(t, fake, optionsModel(contextID, "West"))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}
	if got, want := writeKinds(fake.Writes()), []string{"DELETE 2", "DELETE 1"}; !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
	if got, want := fake.OptionValues(contextID), []string{"West"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
}

// numberedOptions returns n option values in order, each with suffix.
func numberedOptions(n int, suffix string) []string {
	values := make([]string, 0, n)
	for i := range n {
		values = append(values, fmt.Sprintf("Option %04d%s", i, suffix))
	}
	return values
}

// Jira adds at most 1,000 options per request.
func TestCustomFieldContextOptionsApply_addsInBatches(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")

	values := numberedOptions(1001, "")
	ok, diags := applyOptions(t, fake, optionsModel(contextID, values...))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}
	if got, want := writeKinds(fake.Writes()), []string{"POST option", "POST option"}; !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
	if got := fake.OptionValues(contextID); !slices.Equal(got, values) {
		t.Errorf("context has %d options in another order, want the %d planned", len(got), len(values))
	}
}

// Jira updates and moves at most 1,000 options per request. The second move goes after
// the last option of the first.
func TestCustomFieldContextOptionsApply_updatesAndMovesInBatches(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions(numberedOptions(1001, "")...)...)
	before := fake.Options(contextID)

	desired := numberedOptions(1001, "!")
	slices.Reverse(desired)
	ok, diags := applyOptions(t, fake, optionsModel(contextID, desired...))
	if !ok || diags.HasError() {
		t.Fatalf("apply: ok=%v diags=%v", ok, diags)
	}
	writes := fake.Writes()
	if got, want := writeKinds(writes), []string{"PUT option", "PUT option", "PUT move", "PUT move"}; !slices.Equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	if !strings.Contains(writes[2], `"position":"First"`) || strings.Contains(writes[2], `"after"`) {
		t.Errorf("first move = %.120s..., want position First", writes[2])
	}
	// The first move puts options 1000 down to 1 at the top, so the second goes after option 1.
	if want := fmt.Sprintf(`"after":"%s"`, before[1].ID); !strings.Contains(writes[3], want) {
		t.Errorf("second move = %s, want %s", writes[3], want)
	}

	want := make([]string, 0, len(desired))
	for _, v := range desired {
		want = append(want, strings.TrimSuffix(v, "!")+" (disabled)")
	}
	if got := fake.OptionValues(contextID); !slices.Equal(got, want) {
		t.Errorf("context options differ from the %d planned, disabled and reversed", len(want))
	}
}

func TestCustomFieldContextOptionsDelete_onlyListedOptions(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Size")
	fake.SetOptions(contextID, fakeOptions("A", "B", "C")...)

	r := &customFieldContextOptionsResource{client: newCtxTestClient(t, fake)}
	var diags diag.Diagnostics
	if !r.deleteOptions(context.Background(), *optionsModel(contextID, "A", "C"), &diags) || diags.HasError() {
		t.Fatalf("deleteOptions: diags=%v", diags)
	}
	if got, want := fake.OptionValues(contextID), []string{"B"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
}

func TestCustomFieldContextOptionsDelete_deletesSecondLevelFirst(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	contextID := fake.AddField(ctxTestFieldID, "Region")
	fake.SetOptions(contextID,
		FakeFieldOption{ID: "1", Value: "East"},
		FakeFieldOption{ID: "2", Value: "NY", Parent: "1"},
		FakeFieldOption{ID: "3", Value: "West"},
	)

	r := &customFieldContextOptionsResource{client: newCtxTestClient(t, fake)}
	var diags diag.Diagnostics
	if !r.deleteOptions(context.Background(), *optionsModel(contextID, "East"), &diags) || diags.HasError() {
		t.Fatalf("deleteOptions: diags=%v", diags)
	}
	if got, want := writeKinds(fake.Writes()), []string{"DELETE 2", "DELETE 1"}; !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
	if got, want := fake.OptionValues(contextID), []string{"West"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
}

func TestCustomFieldContextOptionsDelete_missingContextIsDone(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	fake.AddField(ctxTestFieldID, "Size")

	r := &customFieldContextOptionsResource{client: newCtxTestClient(t, fake)}
	var diags diag.Diagnostics
	if !r.deleteOptions(context.Background(), *optionsModel("99999", "A"), &diags) || diags.HasError() {
		t.Errorf("deleteOptions on a missing context: diags=%v, want success", diags)
	}
}

func TestReadCustomFieldContext_globalAndScoped(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	globalID := fake.AddField(ctxTestFieldID, "Size")
	scopedID := fake.AddContext(ctxTestFieldID, "DEV", []string{"10002", "10001"}, []string{"10000"})
	client := newCtxTestClient(t, fake)

	global, found, err := readCustomFieldContext(context.Background(), client, ctxTestFieldID, globalID)
	if err != nil || !found {
		t.Fatalf("global: found=%v err=%v", found, err)
	}
	if len(global.ProjectIDs) != 0 || len(global.IssueTypeIDs) != 0 {
		t.Errorf("global context: projects %q, issue types %q, want none", global.ProjectIDs, global.IssueTypeIDs)
	}

	scoped, found, err := readCustomFieldContext(context.Background(), client, ctxTestFieldID, scopedID)
	if err != nil || !found {
		t.Fatalf("scoped: found=%v err=%v", found, err)
	}
	if !slices.Equal(scoped.ProjectIDs, []string{"10001", "10002"}) || !slices.Equal(scoped.IssueTypeIDs, []string{"10000"}) {
		t.Errorf("scoped context: projects %q, issue types %q", scoped.ProjectIDs, scoped.IssueTypeIDs)
	}

	if _, found, err := readCustomFieldContext(context.Background(), client, ctxTestFieldID, "99999"); err != nil || found {
		t.Errorf("missing context: found=%v err=%v, want not found", found, err)
	}
	if _, found, err := readCustomFieldContext(context.Background(), client, "customfield_99999", globalID); err != nil || found {
		t.Errorf("missing field: found=%v err=%v, want not found", found, err)
	}
}

// Moving a context from one project to another must add before it removes. Removing
// first would make it a second global context next to the field's default one.
func TestCustomFieldContextUpdateMembers_addsBeforeRemoving(t *testing.T) {
	fake := NewFakeCustomFieldContexts(t)
	fake.AddField(ctxTestFieldID, "Size")
	contextID := fake.AddContext(ctxTestFieldID, "DEV", []string{"10001"}, nil)

	r := &customFieldContextResource{client: newCtxTestClient(t, fake)}
	var diags diag.Diagnostics
	ok := r.updateMembers(context.Background(), customFieldContextPath(ctxTestFieldID, contextID), "project",
		stringSet([]string{"10002"}), stringSet([]string{"10001"}),
		func(ids []string) any { return customFieldContextProjectsRequest{ProjectIDs: ids} },
		&diags)
	if !ok || diags.HasError() {
		t.Fatalf("updateMembers: diags=%v", diags)
	}

	writes := fake.Writes()
	want := []string{
		"PUT " + ctxTestFieldPrefix + "/" + contextID + `/project {"projectIds":["10002"]}`,
		"POST " + ctxTestFieldPrefix + "/" + contextID + `/project/remove {"projectIds":["10001"]}`,
	}
	if !slices.Equal(writes, want) {
		t.Errorf("writes = %q, want %q", writes, want)
	}
	if _, projects, _, _ := fake.Context(contextID); !slices.Equal(projects, []string{"10002"}) {
		t.Errorf("projects = %q, want [10002]", projects)
	}
}

func TestSplitCustomFieldContextID(t *testing.T) {
	for _, tc := range []struct {
		id        string
		field     string
		contextID string
		ok        bool
	}{
		{"customfield_10100/10200", "customfield_10100", "10200", true},
		{"customfield_10100", "", "", false},
		{"/10200", "", "", false},
		{"customfield_10100/", "", "", false},
		{"customfield_10100/10200/x", "", "", false},
	} {
		field, contextID, ok := splitCustomFieldContextID(tc.id)
		if field != tc.field || contextID != tc.contextID || ok != tc.ok {
			t.Errorf("splitCustomFieldContextID(%q) = %q, %q, %v", tc.id, field, contextID, ok)
		}
	}
}
