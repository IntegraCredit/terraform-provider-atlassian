package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

func newFieldSchemeTestClient(t *testing.T, url string) *atlassian.Client {
	t.Helper()
	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: url, User: "test@test.com", Token: "test-token"})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client
}

func boolPtr(b bool) *bool  { return &b }
func text() fieldValues     { return fieldValues{RendererType: FakeTextRenderer} }
func required() fieldValues { return fieldValues{Required: true, RendererType: FakeTextRenderer} }
func describe(d string) fieldValues {
	return fieldValues{Description: d, RendererType: FakeTextRenderer}
}

func TestFieldSchemeCanonical_unrestricted(t *testing.T) {
	j := jiraSchemeField{
		Defaults: text(),
		WorkTypes: map[string]fieldOverride{
			// Stored attributes equal to the default are not overrides.
			"10001": {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
			"10002": {RendererType: strPtr(FakeTextRenderer)},
		},
	}
	got := j.canonical()
	if got.AvailableOn != nil || got.Values != text() {
		t.Fatalf("canonical = %+v", got)
	}
	if len(got.Overrides) != 1 || *got.Overrides["10001"].Required != true || got.Overrides["10001"].RendererType != nil {
		t.Fatalf("overrides = %+v", got.Overrides)
	}
}

func TestFieldSchemeCanonical_restricted(t *testing.T) {
	// Every work type the same: no overrides.
	j := jiraSchemeField{
		AvailableOn: []string{"10000"},
		WorkTypes: map[string]fieldOverride{
			"10000": {Required: boolPtr(false), Description: strPtr("Epic name"), RendererType: strPtr(FakeTextRenderer)},
		},
	}
	got := j.canonical()
	if !slices.Equal(got.AvailableOn, []string{"10000"}) || got.Values != describe("Epic name") || got.Overrides != nil {
		t.Fatalf("canonical = %+v", got)
	}

	// Most work types required: the field is required, the odd one overrides.
	j = jiraSchemeField{
		AvailableOn: []string{"10001", "10002", "10003"},
		WorkTypes: map[string]fieldOverride{
			"10001": {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
			"10002": {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
			"10003": {Required: boolPtr(false), RendererType: strPtr(FakeTextRenderer)},
		},
	}
	got = j.canonical()
	if got.Values != required() || len(got.Overrides) != 1 || *got.Overrides["10003"].Required {
		t.Fatalf("canonical = %+v", got)
	}

	// A tie takes the lowest work type's value.
	j = jiraSchemeField{
		AvailableOn: []string{"9", "10001"},
		WorkTypes: map[string]fieldOverride{
			"9":     {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
			"10001": {Required: boolPtr(false), RendererType: strPtr(FakeTextRenderer)},
		},
	}
	got = j.canonical()
	if !got.Values.Required || len(got.Overrides) != 1 || *got.Overrides["10001"].Required {
		t.Fatalf("canonical = %+v", got)
	}
}

func TestFieldSchemeResolve(t *testing.T) {
	restricted := jiraSchemeField{
		AvailableOn: []string{"10001", "10002"},
		WorkTypes: map[string]fieldOverride{
			"10001": {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
			"10002": {Required: boolPtr(true), RendererType: strPtr(FakeTextRenderer)},
		},
	}

	cases := []struct {
		name string
		f    schemeField
		j    jiraSchemeField
		same bool
	}{
		{
			name: "required on each work type equals required on the field",
			f: schemeField{AvailableOn: []string{"10001", "10002"}, Values: text(), Overrides: map[string]fieldOverride{
				"10001": {Required: boolPtr(true)}, "10002": {Required: boolPtr(true)},
			}},
			j:    restricted,
			same: true,
		},
		{
			name: "field level form",
			f:    schemeField{AvailableOn: []string{"10001", "10002"}, Values: required()},
			j:    restricted,
			same: true,
		},
		{
			name: "one work type not required",
			f: schemeField{AvailableOn: []string{"10001", "10002"}, Values: required(), Overrides: map[string]fieldOverride{
				"10002": {Required: boolPtr(false)},
			}},
			j: restricted,
		},
		{
			name: "different work types",
			f:    schemeField{AvailableOn: []string{"10001"}, Values: required()},
			j:    restricted,
		},
		{
			name: "override equal to the default that Jira did not store",
			f: schemeField{Values: text(), Overrides: map[string]fieldOverride{
				"10001": {Required: boolPtr(false)},
			}},
			j:    jiraSchemeField{Defaults: text()},
			same: true,
		},
		{
			name: "override Jira lacks",
			f: schemeField{Values: text(), Overrides: map[string]fieldOverride{
				"10001": {Required: boolPtr(true)},
			}},
			j: jiraSchemeField{Defaults: text()},
		},
		{
			name: "override the plan lacks",
			f:    schemeField{Values: text()},
			j:    jiraSchemeField{Defaults: text(), WorkTypes: map[string]fieldOverride{"10001": {Description: strPtr("x")}}},
		},
		{
			name: "missing description equals an empty one",
			f:    schemeField{Values: describe("")},
			j:    jiraSchemeField{Defaults: fieldValues{RendererType: FakeTextRenderer}},
			same: true,
		},
		{
			name: "renderer type differs",
			f:    schemeField{Values: fieldValues{RendererType: FakeWikiRenderer}},
			j:    jiraSchemeField{Defaults: text()},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, same := resolve(tc.f, tc.j); same != tc.same {
				t.Fatalf("resolve same = %v, want %v", same, tc.same)
			}
		})
	}
}

func TestFieldSchemeResolve_fillsUnknownRenderer(t *testing.T) {
	j := jiraSchemeField{Defaults: fieldValues{RendererType: FakeWikiRenderer}}
	got, same := resolve(schemeField{RendererUnknown: true}, j)
	if !same || got.RendererUnknown || got.Values.RendererType != FakeWikiRenderer {
		t.Fatalf("resolve = %+v, %v", got, same)
	}

	// A limited field whose work types disagree cannot take one renderer type.
	j = jiraSchemeField{
		AvailableOn: []string{"10001", "10002"},
		WorkTypes: map[string]fieldOverride{
			"10001": {Required: boolPtr(false), RendererType: strPtr(FakeTextRenderer)},
			"10002": {Required: boolPtr(false), RendererType: strPtr(FakeWikiRenderer)},
		},
	}
	if _, same := resolve(schemeField{AvailableOn: []string{"10001", "10002"}, RendererUnknown: true}, j); same {
		t.Fatal("resolve matched work types with different renderer types to one unknown renderer type")
	}
	f := schemeField{AvailableOn: []string{"10001", "10002"}, RendererUnknown: true, Overrides: map[string]fieldOverride{
		"10002": {RendererType: strPtr(FakeWikiRenderer)},
	}}
	got, same = resolve(f, j)
	if !same || got.Values.RendererType != FakeTextRenderer {
		t.Fatalf("resolve = %+v, %v", got, same)
	}
}

func TestFieldSchemePlanMembership(t *testing.T) {
	current := map[string]jiraSchemeField{
		"summary":            {Locked: true, Defaults: required()},
		"dataclassification": {Locked: true, Hidden: true},
		"labels":             {Defaults: text()},
		"duedate":            {Defaults: text()},
		"description":        {AvailableOn: []string{"10001"}},
	}
	desired := map[string]schemeField{
		"labels":            {Values: text()},
		"description":       {AvailableOn: []string{"10001", "10002"}},
		"customfield_10100": {},
	}
	m := planMembership(desired, current)
	if !slices.Equal(m.Remove, []string{"duedate"}) {
		t.Errorf("remove = %v, want [duedate]", m.Remove)
	}
	if len(m.Associate) != 2 || !slices.Equal(m.Associate["description"], []string{"10001", "10002"}) ||
		m.Associate["customfield_10100"] != nil {
		t.Errorf("associate = %v", m.Associate)
	}
	if _, ok := m.Associate["customfield_10100"]; !ok {
		t.Errorf("associate lacks the new field: %v", m.Associate)
	}
}

func TestFieldSchemePlanParameters_onlyChanges(t *testing.T) {
	current := map[string]jiraSchemeField{
		"summary": {Locked: true, Defaults: required()},
		"labels": {Defaults: text(), WorkTypes: map[string]fieldOverride{
			"10001": {Required: boolPtr(true)},
			"10002": {Description: strPtr("old")},
			// Equal to the default: left alone.
			"10003": {RendererType: strPtr(FakeTextRenderer)},
		}},
		"duedate": {AvailableOn: []string{"10001", "10002"}, WorkTypes: map[string]fieldOverride{
			"10001": {Required: boolPtr(false), RendererType: strPtr(FakeTextRenderer)},
			"10002": {Required: boolPtr(false), RendererType: strPtr(FakeTextRenderer)},
		}},
	}
	desired := map[string]schemeField{
		// Same as Jira, renderer type left to Jira: nothing to send.
		"summary": {Values: fieldValues{Required: true}, RendererUnknown: true},
		"labels": {Values: describe("all"), Overrides: map[string]fieldOverride{
			"10001": {Required: boolPtr(true)},
			"10002": {Description: strPtr("new")},
			// Equal to the field's own: no override to store.
			"10000": {Required: boolPtr(false)},
		}},
		"duedate": {AvailableOn: []string{"10001", "10002"}, Values: text(), Overrides: map[string]fieldOverride{
			"10002": {Required: boolPtr(true), Description: strPtr("Task due")},
		}},
	}

	updates, removals, err := planParameters("7", desired, current)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(updates)
	want := `{"duedate":{"schemeIds":[7],"workTypeParameters":[{"workTypeId":10002,"isRequired":true,"description":"Task due"}]},` +
		`"labels":{"schemeIds":[7],"parameters":{"description":"all"},"workTypeParameters":[{"workTypeId":10002,"description":"new"}]}}`
	if string(got) != want {
		t.Errorf("updates =\n%s\nwant\n%s", got, want)
	}
	if len(removals) != 0 {
		t.Errorf("removals = %+v, want none", removals)
	}

	// Dropping the overrides removes the stored ones that differ.
	desired["labels"] = schemeField{Values: describe("all")}
	_, removals, err = planParameters("7", desired, current)
	if err != nil {
		t.Fatal(err)
	}
	got, _ = json.Marshal(removals)
	want = `[{"FieldID":"labels","Removals":[{"schemeId":7,"workTypeIds":[10001],"parameters":["isRequired"]},` +
		`{"schemeId":7,"workTypeIds":[10002],"parameters":["description"]}]}]`
	if string(got) != want {
		t.Errorf("removals =\n%s\nwant\n%s", got, want)
	}
}

func TestFieldSchemePlanParameters_fieldNotReady(t *testing.T) {
	_, _, err := planParameters("7", map[string]schemeField{"labels": {AvailableOn: []string{"10001"}}},
		map[string]jiraSchemeField{"labels": {Defaults: text()}})
	if err == nil || !strings.Contains(err.Error(), "labels") {
		t.Fatalf("err = %v, want one naming labels", err)
	}
}

func TestFieldSchemeStateFields(t *testing.T) {
	current := map[string]jiraSchemeField{
		"summary":            {Locked: true, Defaults: required()},
		"dataclassification": {Locked: true, Hidden: true, Defaults: text()},
		"labels":             {Defaults: text()},
		"duedate":            {Defaults: text()},
	}

	fields, mismatched := schemeStateFields(map[string]schemeField{"labels": {Values: text()}, "gone": {}}, current, false)
	if got := sortedKeys(fields); !slices.Equal(got, []string{"labels", "duedate"}) {
		t.Errorf("fields = %v, want labels and duedate", got)
	}
	if !slices.Equal(mismatched, []string{"gone"}) {
		t.Errorf("mismatched = %v, want [gone]", mismatched)
	}

	fields, _ = schemeStateFields(nil, current, true)
	if got := sortedKeys(fields); !slices.Equal(got, []string{"labels", "duedate", "summary"}) {
		t.Errorf("imported fields = %v, want labels, duedate and summary", got)
	}

	fields, _ = schemeStateFields(map[string]schemeField{"summary": {Values: required()}}, current, false)
	if _, ok := fields["summary"]; !ok {
		t.Errorf("a locked field in the prior state was dropped: %v", sortedKeys(fields))
	}
}

func TestFieldSchemeApplyFields_againstFake(t *testing.T) {
	fake := NewFakeFieldSchemes(t, DefaultFakeFieldCatalog())
	id := fake.CreateScheme("scheme")
	api := fieldSchemeAPI{client: newFieldSchemeTestClient(t, fake.URL())}
	ctx := context.Background()

	desired := map[string]schemeField{
		"reporter":    {Values: required(), RendererUnknown: true},
		"description": {Values: fieldValues{RendererType: FakeWikiRenderer}},
		"labels": {AvailableOn: []string{"10001", "10002"}, Values: text(), Overrides: map[string]fieldOverride{
			"10001": {Required: boolPtr(true)},
		}},
		"customfield_10100": {Values: fieldValues{RendererType: FakeWikiRenderer}, Overrides: map[string]fieldOverride{
			"10003": {Description: strPtr("Bug only")},
		}},
	}
	if err := api.applyFields(ctx, id, desired); err != nil {
		t.Fatal(err)
	}

	wantFields := []string{"customfield_10000", "customfield_10011", "customfield_10100", "dataclassification",
		"description", "issuetype", "labels", "reporter", "summary"}
	if got := fake.FieldIDs(id); !slices.Equal(got, wantFields) {
		t.Fatalf("fields = %v, want %v", got, wantFields)
	}
	if got := fake.FieldJSON(id, "labels"); got != `{"fieldId":"labels","restrictedToWorkTypes":["10001","10002"],"workTypeParameters":[`+
		`{"isRequired":true,"rendererType":"jira-text-renderer","workTypeId":"10001"},`+
		`{"isRequired":false,"rendererType":"jira-text-renderer","workTypeId":"10002"}]}` {
		t.Errorf("labels = %s", got)
	}
	if got := fake.FieldJSON(id, "customfield_10100"); got != `{"fieldId":"customfield_10100","parameters":{"isRequired":false,`+
		`"rendererType":"atlassian-wiki-renderer"},"workTypeParameters":[{"description":"Bug only","workTypeId":"10003"}]}` {
		t.Errorf("customfield_10100 = %s", got)
	}

	current, err := api.fields(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	fields, mismatched := schemeStateFields(desired, current, false)
	if len(mismatched) != 0 {
		t.Fatalf("mismatched = %v", mismatched)
	}
	if fields["reporter"].Values.RendererType != FakeTextRenderer {
		t.Errorf("reporter renderer type = %q, want Jira's", fields["reporter"].Values.RendererType)
	}

	// Applying the same plan again writes nothing.
	fake.ResetWrites()
	if err := api.applyFields(ctx, id, desired); err != nil {
		t.Fatal(err)
	}
	if w := fake.Writes(); len(w) != 0 {
		t.Errorf("second apply wrote %v", w)
	}

	// Available everywhere again: Jira resets the field, the apply sets it back.
	desired["labels"] = schemeField{Values: text(), Overrides: map[string]fieldOverride{"10001": {Required: boolPtr(true)}}}
	if err := api.applyFields(ctx, id, desired); err != nil {
		t.Fatal(err)
	}
	if got := fake.FieldJSON(id, "labels"); got != `{"fieldId":"labels","parameters":{"isRequired":false,`+
		`"rendererType":"jira-text-renderer"},"workTypeParameters":[{"isRequired":true,"rendererType":"jira-text-renderer","workTypeId":"10001"}]}` {
		t.Errorf("labels = %s", got)
	}
}

func TestFieldSchemeApplyFields_lockedFieldError(t *testing.T) {
	fake := NewFakeFieldSchemes(t, DefaultFakeFieldCatalog())
	id := fake.CreateScheme("scheme")
	api := fieldSchemeAPI{client: newFieldSchemeTestClient(t, fake.URL())}

	err := api.applyFields(context.Background(), id, map[string]schemeField{"summary": {Values: text()}})
	if err == nil || !strings.Contains(err.Error(), "summary: Field summary cannot have required changed") {
		t.Fatalf("err = %v, want Jira's error for summary", err)
	}
}

func TestFieldSchemeApplyFields_batches(t *testing.T) {
	catalog := DefaultFakeFieldCatalog()
	desired := map[string]schemeField{}
	for i := range 250 {
		id := fmt.Sprintf("customfield_%d", 20000+i)
		catalog = append(catalog, FakeFieldDef{ID: id, Ops: FakeOpsRemovable,
			Default: FakeFieldParams{Required: fakeBool(false), Renderer: fakeString(FakeTextRenderer)}})
		desired[id] = schemeField{Values: required(), Overrides: map[string]fieldOverride{
			"10001": {Description: strPtr("a")}, "10002": {Description: strPtr("b")},
		}}
	}
	fake := NewFakeFieldSchemes(t, catalog)
	schemeID := fake.CreateScheme("big")
	api := fieldSchemeAPI{client: newFieldSchemeTestClient(t, fake.URL())}
	ctx := context.Background()

	if err := api.applyFields(ctx, schemeID, desired); err != nil {
		t.Fatal(err)
	}
	if got := len(fake.FieldIDs(schemeID)); got != 250+5 {
		t.Fatalf("scheme has %d fields, want 255 (5 locked)", got)
	}

	// Dropping 500 overrides takes five removal requests of 100.
	for id := range desired {
		desired[id] = schemeField{Values: required()}
	}
	fake.ResetWrites()
	if err := api.applyFields(ctx, schemeID, desired); err != nil {
		t.Fatal(err)
	}
	removalRequests := 0
	for _, w := range fake.Writes() {
		if w == "DELETE "+fieldSchemeParametersPath {
			removalRequests++
		}
	}
	if removalRequests != 5 {
		t.Errorf("sent %d removal requests, want 5: %v", removalRequests, fake.Writes())
	}
}

func TestFieldSchemeBulk_reportsFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"all applied", http.StatusOK, `{"results":[{"fieldId":"a","schemeId":1,"success":true}]}`, ""},
		{"no content", http.StatusNoContent, ``, ""},
		{"partial", http.StatusMultiStatus,
			`{"results":[{"fieldId":"a","schemeId":1,"success":true},{"fieldId":"b","schemeId":1,"workTypeIds":[3],"success":false,"error":"nope"}]}`,
			"b (work types 3): nope"},
		{"error object", http.StatusMultiStatus,
			`{"results":[{"fieldId":"c","schemeId":1,"success":false,"error":{"code":"X","message":"not associated"}}]}`,
			"c: not associated"},
		{"project", http.StatusBadRequest,
			`{"results":[{"projectId":5,"schemeId":1,"success":false,"error":"Field scheme #1 doesn't exist"}]}`,
			"project 5: Field scheme #1 doesn't exist"},
		{"plain error", http.StatusNotFound, `{"errorMessages":["The project was not found."]}`, "The project was not found."},
		{"empty success", http.StatusOK, ``, ""},
		{"truncated partial", http.StatusMultiStatus, `{"results":[{"projectId":5,"schemeId":1,"succ`, "decoding response (status 207)"},
		{"truncated success", http.StatusOK, `{"results":[`, "decoding response (status 200)"},
		{"partial without a failure", http.StatusMultiStatus,
			`{"results":[{"projectId":5,"schemeId":1,"success":true}]}`, "listed no failed item"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			err := fieldSchemeBulk(context.Background(), newFieldSchemeTestClient(t, srv.URL), http.MethodPut, "/x", map[string]any{})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}
