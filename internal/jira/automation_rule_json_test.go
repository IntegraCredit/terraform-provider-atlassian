package jira

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestJSONDifference(t *testing.T) {
	cases := []struct {
		name string
		want string
		got  string
		diff string
	}{
		{name: "equal", want: `{"a":1,"b":[1,2]}`, got: `{"b":[1,2],"a":1}`},
		{name: "server adds keys", want: `{"trigger":{"type":"t"}}`, got: `{"trigger":{"type":"t","id":"7","children":[]},"uuid":"u"}`},
		{name: "empty values match missing keys", want: `{"a":null,"b":false,"c":"","d":[],"e":{}}`, got: `{}`},
		{name: "missing keys match empty values", want: `{}`, got: `{"a":null,"b":false,"c":"","d":[],"e":{}}`},
		{name: "null matches empty array", want: `{"a":[]}`, got: `{"a":null}`},
		{name: "changed value", want: `{"name":"a"}`, got: `{"name":"b"}`, diff: "name"},
		{name: "missing value", want: `{"name":"a"}`, got: `{}`, diff: "name"},
		{name: "true is not missing", want: `{"canOtherRuleTrigger":true}`, got: `{}`, diff: "canOtherRuleTrigger"},
		{name: "added element", want: `{"labels":[]}`, got: `{"labels":["x"]}`, diff: "labels"},
		{name: "array length", want: `{"c":[{"a":1}]}`, got: `{"c":[{"a":1},{"a":2}]}`, diff: "c"},
		{name: "nested", want: `{"c":[{"v":{"x":1}}]}`, got: `{"c":[{"v":{"x":2}}]}`, diff: "c[0].v.x"},
		{name: "array order", want: `{"c":[1,2]}`, got: `{"c":[2,1]}`, diff: "c[0]"},
		{name: "type", want: `{"v":"1"}`, got: `{"v":1}`, diff: "v"},
		{name: "object for string", want: `{"v":{"a":1}}`, got: `{"v":"x"}`, diff: "v"},
		{name: "root", want: `{"a":1}`, got: `[]`, diff: "(root)"},
		{name: "integer above 2^53", want: `{"v":9007199254740993}`, got: `{"v":9007199254740992}`, diff: "v"},
		{name: "same integer above 2^53", want: `{"v":9007199254740993}`, got: `{"v":9007199254740993}`},
		{name: "integer as decimal", want: `{"v":5}`, got: `{"v":5.0}`},
		{name: "exponent", want: `{"v":100}`, got: `{"v":1e2}`},
		{name: "fraction", want: `{"v":0.5}`, got: `{"v":0.25}`, diff: "v"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := decodeJSON(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeJSON(tc.got)
			if err != nil {
				t.Fatal(err)
			}
			if diff := jsonDifference(want, got, ""); diff != tc.diff {
				t.Errorf("jsonDifference(%s, %s) = %q, want %q", tc.want, tc.got, diff, tc.diff)
			}
		})
	}
}

func TestAutomationRuleJSONSemanticEquals(t *testing.T) {
	ctx := context.Background()
	configured := newAutomationRuleJSON(`{"name": "r", "components": []}`)

	equal, diags := newAutomationRuleJSON(`{"components":[],"id":"1","name":"r"}`).StringSemanticEquals(ctx, configured)
	if diags.HasError() || !equal {
		t.Errorf("server rule with added keys: equal = %v, diags = %v; want true", equal, diags)
	}

	equal, _ = newAutomationRuleJSON(`{"name":"renamed"}`).StringSemanticEquals(ctx, configured)
	if equal {
		t.Error("renamed rule counts as equal")
	}

	equal, _ = newAutomationRuleJSON(`not json`).StringSemanticEquals(ctx, configured)
	if equal {
		t.Error("invalid JSON counts as equal")
	}
}

func TestAutomationRuleScope(t *testing.T) {
	const cloudID = "c1"
	cases := []struct {
		scope automationRuleScope
		aris  []string
	}{
		{automationRuleScope{ProjectIDs: []string{"10001", "10000"}}, []string{"ari:cloud:jira:c1:project/10000", "ari:cloud:jira:c1:project/10001"}},
		{automationRuleScope{Global: true}, []string{"ari:cloud:jira::site/c1"}},
		{automationRuleScope{ProjectType: "jira-software"}, []string{"ari:cloud:jira-software::site/c1"}},
	}
	for _, tc := range cases {
		aris := tc.scope.ARIs(cloudID)
		if !slices.Equal(aris, tc.aris) {
			t.Errorf("%+v.ARIs = %v, want %v", tc.scope, aris, tc.aris)
		}
		reversed := slices.Clone(aris)
		slices.Reverse(reversed)
		parsed, err := parseAutomationRuleScope(reversed, cloudID)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(tc.scope.ProjectIDs)
		if parsed.Global != tc.scope.Global || parsed.ProjectType != tc.scope.ProjectType || !slices.Equal(parsed.ProjectIDs, tc.scope.ProjectIDs) {
			t.Errorf("parseAutomationRuleScope(%v) = %+v, want %+v", aris, parsed, tc.scope)
		}
	}

	for _, aris := range [][]string{
		{"ari:cloud:jira:other:project/10000"},
		{"ari:cloud:jira::site/other"},
		{"ari:cloud:confluence::site/c1"},
		{"ari:cloud:jira-servicedesk:c1:operation-team/42"},
		{"ari:cloud:jira-software::site/c1", "ari:cloud:jira-core::site/c1"},
	} {
		if _, err := parseAutomationRuleScope(aris, cloudID); err == nil {
			t.Errorf("parseAutomationRuleScope(%q) succeeded, want an error", aris)
		}
	}
}

func TestFillSchemaVersions(t *testing.T) {
	rule, err := decodeAutomationRule(`{"trigger":{"type":"t"},"components":[
		{"type":"branch","schemaVersion":4,"children":[{"type":"a","conditions":[{"type":"c"}]}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	fillSchemaVersions(rule)
	got, _ := json.Marshal(rule)
	want := `{"components":[{"children":[{"conditions":[{"schemaVersion":null,"type":"c"}],"schemaVersion":null,"type":"a"}],` +
		`"schemaVersion":4,"type":"branch"}],"trigger":{"schemaVersion":null,"type":"t"}}`
	if string(got) != want {
		t.Errorf("fillSchemaVersions =\n%s\nwant\n%s", got, want)
	}
}

// Jira stores its current schemaVersion whatever is sent, so a configured
// one never counts as a difference.
// TestAutomationRuleNumbers keeps a rule's integers above 2^53 exact, from
// the configuration to the request and from Jira's answer to the state.
func TestAutomationRuleNumbers(t *testing.T) {
	const big = `{"components":[{"value":{"id":9007199254740993}}]}`

	rule, err := decodeAutomationRule(big)
	if err != nil {
		t.Fatal(err)
	}
	sent, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if string(sent) != big {
		t.Errorf("request body = %s, want %s", sent, big)
	}

	var resp automationRuleResponse
	if err := json.Unmarshal([]byte(`{"rule":`+big+`}`), &resp); err != nil {
		t.Fatal(err)
	}
	shown, err := normalizeAutomationRule(resp.Rule)
	if err != nil {
		t.Fatal(err)
	}
	if shown != big {
		t.Errorf("normalized rule = %s, want %s", shown, big)
	}

	if _, err := decodeAutomationRule(`{"a":1} {"b":2}`); err == nil {
		t.Error("decodeAutomationRule accepted two JSON values")
	}
}

func TestAutomationRuleDifferenceIgnoresSchemaVersion(t *testing.T) {
	want, _ := decodeJSON(`{"trigger":{"type":"t","schemaVersion":1},"components":[{"type":"a","schemaVersion":1}]}`)
	got, _ := decodeJSON(`{"trigger":{"type":"t","schemaVersion":3},"components":[{"type":"a","schemaVersion":2}]}`)
	if diff := automationRuleDifference(want, got); diff != "" {
		t.Errorf("automationRuleDifference = %q, want none", diff)
	}
	got, _ = decodeJSON(`{"trigger":{"type":"t2","schemaVersion":3},"components":[{"type":"a","schemaVersion":2}]}`)
	if diff := automationRuleDifference(want, got); diff != "trigger.type" {
		t.Errorf("automationRuleDifference = %q, want trigger.type", diff)
	}
}

func TestAutomationRuleParseHint(t *testing.T) {
	err := automationRuleParseHint(errors.New(`POST /rule: unexpected status 400: {"errors":[{"title":"The request body could not be parsed"}]}`))
	if !strings.Contains(err.Error(), "actor, authorAccountId") {
		t.Errorf("hint missing: %s", err)
	}
	other := errors.New("POST /rule: unexpected status 400: The space scope for this rule is invalid")
	if got := automationRuleParseHint(other); got != other {
		t.Errorf("hint added to %q: %q", other, got)
	}
}

func TestNormalizeAutomationRule(t *testing.T) {
	got, err := normalizeAutomationRule(map[string]any{
		"uuid": "u", "state": "ENABLED", "ruleScopeARIs": []any{"a"}, "created": 1.5, "updated": 2.5,
		"name": "<b>", "trigger": map[string]any{"type": "t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Keys sorted and <, > escaped, as Terraform's jsonencode writes them.
	if want := `{"name":"\u003cb\u003e","trigger":{"type":"t"}}`; got != want {
		t.Errorf("normalizeAutomationRule = %s, want %s", got, want)
	}
}

func TestCheckAutomationRuleKeys(t *testing.T) {
	problems := checkAutomationRuleKeys(map[string]any{"name": "x", "uuid": "u", "ruleScopeARIs": nil, "updated": 1})
	if len(problems) != 3 {
		t.Errorf("problems = %q, want 3", problems)
	}
	if problems := checkAutomationRuleKeys(map[string]any{"name": "x", "trigger": map[string]any{}}); len(problems) != 0 {
		t.Errorf("problems = %q, want none", problems)
	}
}

func TestNextCursor(t *testing.T) {
	cases := map[string]string{
		"?cursor=abc%3D&limit=100": "abc=",
		"https://api.atlassian.com/automation/public/jira/c/rest/v1/rule/summary?limit=100&cursor=xyz": "xyz",
		"?limit=100": "",
	}
	for next, want := range cases {
		got, err := nextCursor(next)
		if err != nil || got != want {
			t.Errorf("nextCursor(%q) = %q, %v; want %q", next, got, err, want)
		}
	}
}
