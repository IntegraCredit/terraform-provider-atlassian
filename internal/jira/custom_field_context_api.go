package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// customFieldContextAPIResponse is one context from GET /rest/api/3/field/{fieldId}/context.
type customFieldContextAPIResponse struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	IsGlobalContext bool   `json:"isGlobalContext"`
	IsAnyIssueType  bool   `json:"isAnyIssueType"`
}

// isFieldGlobal reports whether the context applies to every project and every issue
// type. Jira calls it the global context of the field: a field has at most one, and
// Jira refuses to delete it or limit it to projects. A context for every project but
// only some issue types has neither restriction.
func (c customFieldContextAPIResponse) isFieldGlobal() bool {
	return c.IsGlobalContext && c.IsAnyIssueType
}

// customFieldContext is a context with the projects and issue types it applies to.
// Both lists are empty when the context applies to all of them.
type customFieldContext struct {
	customFieldContextAPIResponse
	ProjectIDs   []string
	IssueTypeIDs []string
}

// customFieldContextProjectMapping is one row of GET .../context/projectmapping.
// A global context has a row without a project.
type customFieldContextProjectMapping struct {
	ContextID       string `json:"contextId"`
	ProjectID       string `json:"projectId"`
	IsGlobalContext bool   `json:"isGlobalContext"`
}

// customFieldContextIssueTypeMapping is one row of GET .../context/issuetypemapping.
// A context for any issue type has a row without an issue type.
type customFieldContextIssueTypeMapping struct {
	ContextID      string `json:"contextId"`
	IssueTypeID    string `json:"issueTypeId"`
	IsAnyIssueType bool   `json:"isAnyIssueType"`
}

// customFieldContextOptionAPIResponse is one option from GET .../context/{contextId}/option.
// OptionID is the parent option of a cascading select's second level, and empty otherwise.
type customFieldContextOptionAPIResponse struct {
	ID       string `json:"id"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled"`
	OptionID string `json:"optionId,omitempty"`
}

func customFieldContextsPath(fieldID string) string {
	return fmt.Sprintf("/rest/api/3/field/%s/context", atlassian.PathEscape(fieldID))
}

func customFieldContextPath(fieldID, contextID string) string {
	return customFieldContextsPath(fieldID) + "/" + atlassian.PathEscape(contextID)
}

func customFieldContextOptionsPath(fieldID, contextID string) string {
	return customFieldContextPath(fieldID, contextID) + "/option"
}

// customFieldContextID is the Terraform ID of a context and of its options: {field_id}/{context_id}.
func customFieldContextID(fieldID, contextID string) string {
	return fieldID + "/" + contextID
}

// listCustomFieldContexts returns every context of a field. found is false when Jira
// answers 404, because the field does not exist.
func listCustomFieldContexts(ctx context.Context, client *atlassian.Client, fieldID string) ([]customFieldContextAPIResponse, bool, error) {
	raw, statusCode, err := client.GetAllPagesWithStatus(ctx, customFieldContextsPath(fieldID))
	if err != nil {
		return nil, false, err
	}
	if statusCode == http.StatusNotFound {
		return nil, false, nil
	}

	contexts := make([]customFieldContextAPIResponse, 0, len(raw))
	for _, item := range raw {
		var c customFieldContextAPIResponse
		if err := json.Unmarshal(item, &c); err != nil {
			return nil, false, fmt.Errorf("parsing custom field context: %w", err)
		}
		contexts = append(contexts, c)
	}
	return contexts, true, nil
}

// readCustomFieldContext returns one context of a field with its projects and issue
// types. found is false when the field or the context does not exist.
func readCustomFieldContext(ctx context.Context, client *atlassian.Client, fieldID, contextID string) (*customFieldContext, bool, error) {
	raw, statusCode, err := client.GetAllPagesWithStatus(ctx,
		customFieldContextsPath(fieldID)+"?contextId="+atlassian.QueryEscape(contextID))
	if err != nil {
		return nil, false, err
	}
	if statusCode == http.StatusNotFound {
		return nil, false, nil
	}

	var found *customFieldContextAPIResponse
	for _, item := range raw {
		var c customFieldContextAPIResponse
		if err := json.Unmarshal(item, &c); err != nil {
			return nil, false, fmt.Errorf("parsing custom field context: %w", err)
		}
		if c.ID == contextID {
			found = &c
			break
		}
	}
	if found == nil {
		return nil, false, nil
	}

	result := &customFieldContext{
		customFieldContextAPIResponse: *found,
		ProjectIDs:                    []string{},
		IssueTypeIDs:                  []string{},
	}

	if !found.IsGlobalContext {
		raw, err := client.GetAllPages(ctx,
			customFieldContextsPath(fieldID)+"/projectmapping?contextId="+atlassian.QueryEscape(contextID))
		if err != nil {
			return nil, false, fmt.Errorf("reading the projects of custom field context %s: %w", contextID, err)
		}
		for _, item := range raw {
			var m customFieldContextProjectMapping
			if err := json.Unmarshal(item, &m); err != nil {
				return nil, false, fmt.Errorf("parsing custom field context project mapping: %w", err)
			}
			if m.ContextID == contextID && m.ProjectID != "" {
				result.ProjectIDs = append(result.ProjectIDs, m.ProjectID)
			}
		}
	}

	if !found.IsAnyIssueType {
		raw, err := client.GetAllPages(ctx,
			customFieldContextsPath(fieldID)+"/issuetypemapping?contextId="+atlassian.QueryEscape(contextID))
		if err != nil {
			return nil, false, fmt.Errorf("reading the issue types of custom field context %s: %w", contextID, err)
		}
		for _, item := range raw {
			var m customFieldContextIssueTypeMapping
			if err := json.Unmarshal(item, &m); err != nil {
				return nil, false, fmt.Errorf("parsing custom field context issue type mapping: %w", err)
			}
			if m.ContextID == contextID && m.IssueTypeID != "" {
				result.IssueTypeIDs = append(result.IssueTypeIDs, m.IssueTypeID)
			}
		}
	}

	slices.Sort(result.ProjectIDs)
	slices.Sort(result.IssueTypeIDs)
	return result, true, nil
}

// allProjectsClash returns another context of the field that applies to every project
// and shares an issue type with issueTypeIDs, where empty means every issue type. Jira
// refuses two such contexts. A context for every issue type clashes only with another
// one for every issue type. It returns "" when there is no clash.
func allProjectsClash(ctx context.Context, client *atlassian.Client, fieldID, contextID string, issueTypeIDs []string) (string, error) {
	contexts, _, err := listCustomFieldContexts(ctx, client, fieldID)
	if err != nil {
		return "", err
	}
	for _, c := range contexts {
		if c.ID == contextID || !c.IsGlobalContext {
			continue
		}
		switch {
		case len(issueTypeIDs) == 0 && c.IsAnyIssueType:
			return c.ID, nil
		case len(issueTypeIDs) == 0 || c.IsAnyIssueType:
			continue
		}
		other, found, err := readCustomFieldContext(ctx, client, fieldID, c.ID)
		if err != nil {
			return "", err
		}
		if found && slices.ContainsFunc(other.IssueTypeIDs, func(id string) bool { return slices.Contains(issueTypeIDs, id) }) {
			return c.ID, nil
		}
	}
	return "", nil
}

// readCustomFieldContextOptions returns the first-level options of a context in Jira's
// order. A cascading select's second-level options are left out. found is false when
// the field or the context does not exist.
func readCustomFieldContextOptions(ctx context.Context, client *atlassian.Client, fieldID, contextID string) ([]customFieldContextOptionAPIResponse, bool, error) {
	options, _, found, err := readCustomFieldContextOptionTree(ctx, client, fieldID, contextID)
	return options, found, err
}

// readCustomFieldContextOptionTree is readCustomFieldContextOptions that also returns the
// IDs of a cascading select's second-level options, keyed by the ID of their first-level
// option. Jira deletes an option only once it has no second-level options.
func readCustomFieldContextOptionTree(ctx context.Context, client *atlassian.Client, fieldID, contextID string) ([]customFieldContextOptionAPIResponse, map[string][]string, bool, error) {
	all, statusCode, err := readAllCustomFieldContextOptions(ctx, client, fieldID, contextID)
	if err != nil || statusCode == http.StatusNotFound {
		return nil, nil, statusCode != http.StatusNotFound, err
	}
	options, children := splitCustomFieldContextOptions(all)
	return options, children, true, nil
}

// readCustomFieldContextOptionsWithStatus is readCustomFieldContextOptions with the
// status of the first request, so a caller can tell a field type without options
// (400) from a missing context (404).
func readCustomFieldContextOptionsWithStatus(ctx context.Context, client *atlassian.Client, fieldID, contextID string) ([]customFieldContextOptionAPIResponse, int, error) {
	all, statusCode, err := readAllCustomFieldContextOptions(ctx, client, fieldID, contextID)
	if err != nil || statusCode == http.StatusNotFound {
		return nil, statusCode, err
	}
	options, _ := splitCustomFieldContextOptions(all)
	return options, statusCode, nil
}

// readAllCustomFieldContextOptions returns every option of a context as Jira lists them,
// second-level options included, with the status of the first request.
func readAllCustomFieldContextOptions(ctx context.Context, client *atlassian.Client, fieldID, contextID string) ([]customFieldContextOptionAPIResponse, int, error) {
	raw, statusCode, err := client.GetAllPagesWithStatus(ctx, customFieldContextOptionsPath(fieldID, contextID))
	if err != nil || statusCode == http.StatusNotFound {
		return nil, statusCode, err
	}

	options := make([]customFieldContextOptionAPIResponse, 0, len(raw))
	for _, item := range raw {
		var o customFieldContextOptionAPIResponse
		if err := json.Unmarshal(item, &o); err != nil {
			return nil, statusCode, fmt.Errorf("parsing custom field option: %w", err)
		}
		options = append(options, o)
	}
	return options, statusCode, nil
}

// splitCustomFieldContextOptions returns the first-level options in their order, and the
// IDs of the second-level options keyed by the ID of their first-level option.
func splitCustomFieldContextOptions(all []customFieldContextOptionAPIResponse) ([]customFieldContextOptionAPIResponse, map[string][]string) {
	options := make([]customFieldContextOptionAPIResponse, 0, len(all))
	children := map[string][]string{}
	for _, o := range all {
		if o.OptionID != "" {
			children[o.OptionID] = append(children[o.OptionID], o.ID)
			continue
		}
		options = append(options, o)
	}
	return options, children
}

// stringSet builds a set of strings for state.
func stringSet(values []string) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, types.StringValue(v))
	}
	return types.SetValueMust(types.StringType, elements)
}
