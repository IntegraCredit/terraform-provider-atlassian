package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// Rule states of the automation rule API.
const (
	automationRuleEnabled  = "ENABLED"
	automationRuleDisabled = "DISABLED"
)

// automationProjectTypePattern matches a Jira project type key, such as
// jira-software, as rule scope ARIs name it.
var automationProjectTypePattern = regexp.MustCompile(`^jira-[a-z]+(-[a-z]+)*$`)

// automationRuleAttributeKeys are the keys of a rule's JSON that the
// resource sets from its own attributes, mapped to the attribute to use.
var automationRuleAttributeKeys = map[string]string{
	"uuid":          "id (import the rule instead)",
	"state":         "enabled",
	"ruleScopeARIs": "global, project_ids or project_type",
}

// automationRuleReadOnlyKeys are the keys of a rule's JSON that only the
// server sets.
var automationRuleReadOnlyKeys = []string{"created", "updated"}

// automationRuleResponse is the response of GET /rule/{ruleUuid}. The rule's
// JSON is not fully documented, so it stays a generic object.
type automationRuleResponse struct {
	Rule map[string]any `json:"rule"`
}

// UnmarshalJSON decodes the rule with its numbers as json.Number, so that
// sending the rule back or comparing it keeps every digit.
func (r *automationRuleResponse) UnmarshalJSON(data []byte) error {
	var raw struct {
		Rule json.RawMessage `json:"rule"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Rule = nil
	if len(raw.Rule) == 0 {
		return nil
	}
	return unmarshalJSONNumbers(raw.Rule, &r.Rule)
}

// automationRuleUUIDResponse is the response of a rule create or update.
type automationRuleUUIDResponse struct {
	RuleUUID string `json:"ruleUuid"`
}

// automationRuleSummary is one rule of GET /rule/summary.
type automationRuleSummary struct {
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// automationRuleSummaryPage is a page of GET /rule/summary. links.next holds
// the next page's query string, such as "?cursor=abc&limit=100", or null on
// the last page.
type automationRuleSummaryPage struct {
	Links struct {
		Next *string `json:"next"`
	} `json:"links"`
	Data []automationRuleSummary `json:"data"`
}

// automationRuleScope is where a rule runs: on the whole site, in every
// project of one project type, or in some projects. Jira takes no other
// combination.
type automationRuleScope struct {
	Global      bool
	ProjectIDs  []string
	ProjectType string
}

// ARIs returns the Atlassian resource identifiers (ARIs) of the scope: the
// site, ari:cloud:jira::site/{cloudId}; a project type, such as
// ari:cloud:jira-software::site/{cloudId}; or a project,
// ari:cloud:jira:{cloudId}:project/{projectId}.
func (s automationRuleScope) ARIs(cloudID string) []string {
	var aris []string
	if s.Global {
		aris = append(aris, fmt.Sprintf("ari:cloud:jira::site/%s", cloudID))
	}
	if s.ProjectType != "" {
		aris = append(aris, fmt.Sprintf("ari:cloud:%s::site/%s", s.ProjectType, cloudID))
	}
	for _, projectID := range s.ProjectIDs {
		aris = append(aris, fmt.Sprintf("ari:cloud:jira:%s:project/%s", cloudID, projectID))
	}
	sort.Strings(aris)
	return aris
}

// parseAutomationRuleScope reads a rule's scope ARIs. It returns an error for
// an ARI of another site or of a kind the resource does not manage, such as
// a Jira Service Management team.
func parseAutomationRuleScope(aris []string, cloudID string) (automationRuleScope, error) {
	var scope automationRuleScope
	projectPrefix := fmt.Sprintf("ari:cloud:jira:%s:project/", cloudID)
	siteSuffix := "::site/" + cloudID

	for _, ari := range aris {
		switch {
		case strings.HasPrefix(ari, projectPrefix):
			scope.ProjectIDs = append(scope.ProjectIDs, strings.TrimPrefix(ari, projectPrefix))
		case ari == "ari:cloud:jira"+siteSuffix:
			scope.Global = true
		case strings.HasPrefix(ari, "ari:cloud:jira-") && strings.HasSuffix(ari, siteSuffix) && scope.ProjectType == "":
			scope.ProjectType = strings.TrimSuffix(strings.TrimPrefix(ari, "ari:cloud:"), siteSuffix)
		default:
			return automationRuleScope{}, fmt.Errorf(
				"the rule's scope %q is not a project, a project type or the whole site of this site (cloud ID %s), "+
					"or is a second project type", ari, cloudID)
		}
	}

	sort.Strings(scope.ProjectIDs)
	return scope, nil
}

// decodeAutomationRule decodes a rule's JSON as configured: one JSON object,
// with its numbers as json.Number.
func decodeAutomationRule(s string) (map[string]any, error) {
	var rule map[string]any
	if err := unmarshalJSONNumbers([]byte(s), &rule); err != nil {
		return nil, fmt.Errorf("rule must be a JSON object: %w", err)
	}
	if rule == nil {
		return nil, fmt.Errorf("rule must be a JSON object, not null")
	}
	return rule, nil
}

// checkAutomationRuleKeys returns an error for each key of a configured rule
// that the resource or the server sets.
func checkAutomationRuleKeys(rule map[string]any) []string {
	var problems []string
	for _, key := range sortedKeys(automationRuleAttributeKeys) {
		if _, ok := rule[key]; ok {
			problems = append(problems, fmt.Sprintf("Remove %q from rule: set it with %s.", key, automationRuleAttributeKeys[key]))
		}
	}
	for _, key := range automationRuleReadOnlyKeys {
		if _, ok := rule[key]; ok {
			problems = append(problems, fmt.Sprintf("Remove %q from rule: only Jira sets it.", key))
		}
	}
	return problems
}

// automationRuleRequiredKeys are the keys a rule must have for the API to
// parse it, found on a real site. Of the trigger's and each component's
// keys, schemaVersion must be there, but may be null.
var automationRuleRequiredKeys = []string{
	"name", "actor", "authorAccountId", "canOtherRuleTrigger", "notifyOnError", "writeAccessType", "trigger", "components",
}

// automationRuleParseHint explains Jira's 400 "The request body could not be
// parsed", which is all it says when a rule lacks a key it needs.
func automationRuleParseHint(err error) error {
	if err == nil || !strings.Contains(err.Error(), "could not be parsed") {
		return err
	}
	return fmt.Errorf("%w\n\nJira cannot parse a rule without these keys: %s. Their values must not be null, "+
		"except canOtherRuleTrigger's", err, strings.Join(automationRuleRequiredKeys, ", "))
}

// fillSchemaVersions sets schemaVersion to null on the trigger and on each
// component, at any depth, that has none. Jira needs the key on each of them
// and always stores its current version, whatever is sent, so null asks for
// that version.
func fillSchemaVersions(rule map[string]any) {
	if trigger, ok := rule["trigger"].(map[string]any); ok {
		fillComponentSchemaVersions(trigger)
	}
	if components, ok := rule["components"].([]any); ok {
		for _, c := range components {
			if component, ok := c.(map[string]any); ok {
				fillComponentSchemaVersions(component)
			}
		}
	}
}

func fillComponentSchemaVersions(component map[string]any) {
	if _, ok := component["schemaVersion"]; !ok {
		component["schemaVersion"] = nil
	}
	for _, key := range []string{"children", "conditions"} {
		items, _ := component[key].([]any)
		for _, item := range items {
			if child, ok := item.(map[string]any); ok {
				fillComponentSchemaVersions(child)
			}
		}
	}
}

// withoutSchemaVersions returns a decoded rule without its schemaVersion
// keys, at any depth. Jira replaces a configured schemaVersion with its
// current one, so the key cannot be compared.
func withoutSchemaVersions(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, item := range t {
			if k == "schemaVersion" {
				continue
			}
			m[k] = withoutSchemaVersions(item)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, item := range t {
			s[i] = withoutSchemaVersions(item)
		}
		return s
	default:
		return v
	}
}

// automationRuleDifference returns "" when got, a rule's JSON as Jira
// returns it, holds everything in want, the configured rule, or else the
// path of the first difference. schemaVersion keys are left out.
func automationRuleDifference(want, got any) string {
	return jsonDifference(withoutSchemaVersions(want), got, "")
}

// normalizeAutomationRule returns a rule's JSON as the resource shows it: the
// rule the server returned, without the keys that the resource's other
// attributes show or that only the server sets, with sorted keys.
func normalizeAutomationRule(rule map[string]any) (string, error) {
	shown := make(map[string]any, len(rule))
	for key, value := range rule {
		if _, ok := automationRuleAttributeKeys[key]; ok {
			continue
		}
		shown[key] = value
	}
	for _, key := range automationRuleReadOnlyKeys {
		delete(shown, key)
	}

	raw, err := json.Marshal(shown)
	if err != nil {
		return "", fmt.Errorf("encoding the rule: %w", err)
	}
	return string(raw), nil
}

// automationRuleState returns the state of the API for enabled.
func automationRuleState(enabled bool) string {
	if enabled {
		return automationRuleEnabled
	}
	return automationRuleDisabled
}

// automationRulePath returns the path of a rule on the automation client.
func automationRulePath(uuid string) string {
	return "/rule/" + atlassian.PathEscape(uuid)
}

// getAutomationRule reads a rule. found is false when the rule does not
// exist.
func getAutomationRule(ctx context.Context, client *atlassian.Client, uuid string) (rule map[string]any, found bool, err error) {
	var resp automationRuleResponse
	status, err := client.GetWithStatus(ctx, automationRulePath(uuid), &resp)
	if status == http.StatusNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if resp.Rule == nil {
		return nil, false, fmt.Errorf("GET %s returned no rule", automationRulePath(uuid))
	}
	return resp.Rule, true, nil
}

// setAutomationRuleState enables or disables a rule. found is false when the
// rule does not exist.
func setAutomationRuleState(ctx context.Context, client *atlassian.Client, uuid string, enabled bool) (found bool, err error) {
	body := map[string]string{"value": automationRuleState(enabled)}
	status, err := putWithStatus(ctx, client, automationRulePath(uuid)+"/state", body)
	if status == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// setAutomationRuleScope sets the ARIs a rule runs in.
func setAutomationRuleScope(ctx context.Context, client *atlassian.Client, uuid string, aris []string) error {
	body := map[string][]string{"ruleScopeARIs": aris}
	_, err := putWithStatus(ctx, client, automationRulePath(uuid)+"/rule-scope", body)
	return err
}

// putWithStatus sends a PUT whose response has no body the caller needs,
// and returns its status. On 404 it returns (404, nil).
func putWithStatus(ctx context.Context, client *atlassian.Client, path string, body any) (int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("marshaling request body: %w", err)
	}

	resp, err := client.Do(ctx, http.MethodPut, path, raw)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return http.StatusNotFound, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("PUT %s: unexpected status %d: %s", path, resp.StatusCode, readBody(resp))
	}
	return resp.StatusCode, nil
}

// readBody returns a response's body for an error message.
func readBody(resp *http.Response) string {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return string(raw)
}

// listAutomationRuleSummaries returns the summary of every rule of the site,
// page by page.
func listAutomationRuleSummaries(ctx context.Context, client *atlassian.Client) ([]automationRuleSummary, error) {
	var all []automationRuleSummary
	path := "/rule/summary?limit=100"

	for {
		var page automationRuleSummaryPage
		if err := client.Get(ctx, path, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)

		if page.Links.Next == nil || *page.Links.Next == "" || len(page.Data) == 0 {
			return all, nil
		}
		cursor, err := nextCursor(*page.Links.Next)
		if err != nil {
			return nil, err
		}
		if cursor == "" {
			return all, nil
		}
		path = "/rule/summary?limit=100&cursor=" + atlassian.QueryEscape(cursor)
	}
}

// nextCursor returns the cursor of a page's links.next: a query string such
// as "?cursor=abc&limit=100", or, from before August 2025, a whole URL.
func nextCursor(next string) (string, error) {
	query := next
	if i := strings.Index(next, "?"); i >= 0 {
		query = next[i+1:]
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", fmt.Errorf("reading the next page's cursor from %q: %w", next, err)
	}
	return values.Get("cursor"), nil
}
