package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

const prioritySchemesPath = "/rest/api/3/priorityscheme"

// prioritySchemePath returns the API path of the priority scheme with the ID.
func prioritySchemePath(id string) string {
	return prioritySchemesPath + "/" + atlassian.PathEscape(id)
}

// prioritySchemeAPIItem is a priority scheme as GET /rest/api/3/priorityscheme
// lists it. The IDs are json.Numbers, which read a number or a string.
type prioritySchemeAPIItem struct {
	ID                json.Number `json:"id"`
	Name              string      `json:"name"`
	Description       string      `json:"description"`
	DefaultPriorityID json.Number `json:"defaultPriorityId"`
	// The spec lists both isDefault and default.
	IsDefault bool `json:"isDefault"`
	Default   bool `json:"default"`
}

// isDefault reports whether the scheme is Jira's default priority scheme.
func (item prioritySchemeAPIItem) isDefault() bool {
	return item.IsDefault || item.Default
}

// prioritySchemeAPIRef is the part of a priority or project in a priority
// scheme's lists that the provider reads.
type prioritySchemeAPIRef struct {
	ID   json.Number `json:"id"`
	Name string      `json:"name"`
}

// jiraTaskRef is the in-progress task in Jira's answer to a priority scheme
// create or update, which moves issues to their new priorities.
type jiraTaskRef struct {
	ID string `json:"id"`
}

// prioritySchemeDetails is a priority scheme with all its priorities and
// projects, sorted by ID.
type prioritySchemeDetails struct {
	ID                string
	Name              string
	Description       string
	DefaultPriorityID string
	IsDefault         bool
	PriorityIDs       []string
	ProjectIDs        []string
}

// prioritySchemeWant is what the configuration asks a priority scheme to be.
type prioritySchemeWant struct {
	Name              string
	Description       string
	DefaultPriorityID string
	PriorityIDs       []string
	ProjectIDs        []string
}

// prioritySchemeChangeIDs is a list of IDs that join or leave a scheme.
type prioritySchemeChangeIDs struct {
	IDs []int64 `json:"ids"`
}

// prioritySchemeChanges are the priorities or projects an update adds to and
// removes from a scheme.
type prioritySchemeChanges struct {
	Add    *prioritySchemeChangeIDs `json:"add,omitempty"`
	Remove *prioritySchemeChangeIDs `json:"remove,omitempty"`
}

// prioritySchemeCreateRequest is the body of POST /rest/api/3/priorityscheme.
type prioritySchemeCreateRequest struct {
	Name              string  `json:"name"`
	Description       string  `json:"description,omitempty"`
	DefaultPriorityID int64   `json:"defaultPriorityId"`
	PriorityIDs       []int64 `json:"priorityIds"`
}

// prioritySchemeUpdateRequest is the body of PUT /rest/api/3/priorityscheme/{id}.
// Mappings holds "in" and "out", each from a priority ID to the ID of the
// priority its issues get.
type prioritySchemeUpdateRequest struct {
	Name              string                      `json:"name"`
	Description       string                      `json:"description"`
	DefaultPriorityID int64                       `json:"defaultPriorityId"`
	Priorities        *prioritySchemeChanges      `json:"priorities,omitempty"`
	Projects          *prioritySchemeChanges      `json:"projects,omitempty"`
	Mappings          map[string]map[string]int64 `json:"mappings,omitempty"`
}

// prioritySchemeMappingsRequest is the body of POST
// /rest/api/3/priorityscheme/mappings, which lists the priorities that need
// an "in" mapping for a change. Jira answers HTTP 500 when the priorities or
// the projects are missing, so both are sent, with empty lists when nothing
// changes.
type prioritySchemeMappingsRequest struct {
	SchemeID   int64                           `json:"schemeId"`
	StartAt    int                             `json:"startAt"`
	MaxResults int                             `json:"maxResults"`
	Priorities prioritySchemeMappingPriorities `json:"priorities"`
	Projects   prioritySchemeMappingProjects   `json:"projects"`
}

// prioritySchemeMappingPriorities are the priorities a change adds and removes.
type prioritySchemeMappingPriorities struct {
	Add    []int64 `json:"add"`
	Remove []int64 `json:"remove"`
}

// prioritySchemeMappingProjects are the projects a change adds.
type prioritySchemeMappingProjects struct {
	Add []int64 `json:"add"`
}

// prioritySchemeRemovalRequest takes priorities out of a scheme and changes
// nothing else of it.
type prioritySchemeRemovalRequest struct {
	Priorities prioritySchemeChanges       `json:"priorities"`
	Mappings   map[string]map[string]int64 `json:"mappings,omitempty"`
}

// missingPriorityMappingsError says which priorities a change needs an "in"
// mapping for, and the configuration lacks.
type missingPriorityMappingsError struct {
	priorities []string
}

func (e *missingPriorityMappingsError) Error() string {
	return "Jira needs to move the issues with these priorities to a priority of the scheme, and in_mappings " +
		"does not say where:\n  " + strings.Join(e.priorities, "\n  ") + "\nAdd an in_mappings entry from each " +
		"of them to a priority in priority_ids."
}

// parseIDs converts IDs to the numbers Jira's priority scheme API takes.
func parseIDs(ids []string) ([]int64, error) {
	numbers := make([]int64, 0, len(ids))
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ID %q is not a number", id)
		}
		numbers = append(numbers, n)
	}
	return numbers, nil
}

// diffIDs returns the IDs of want that current lacks, and those of current
// that want lacks, each sorted.
func diffIDs(current, want []string) (add, remove []string) {
	for _, id := range want {
		if !slices.Contains(current, id) {
			add = append(add, id)
		}
	}
	for _, id := range current {
		if !slices.Contains(want, id) {
			remove = append(remove, id)
		}
	}
	sort.Strings(add)
	sort.Strings(remove)
	return add, remove
}

// changeIDs returns the add and remove lists of an update, or nil when it
// changes nothing.
func changeIDs(add, remove []string) (*prioritySchemeChanges, error) {
	if len(add) == 0 && len(remove) == 0 {
		return nil, nil
	}
	changes := &prioritySchemeChanges{}
	if len(add) > 0 {
		ids, err := parseIDs(add)
		if err != nil {
			return nil, err
		}
		changes.Add = &prioritySchemeChangeIDs{IDs: ids}
	}
	if len(remove) > 0 {
		ids, err := parseIDs(remove)
		if err != nil {
			return nil, err
		}
		changes.Remove = &prioritySchemeChangeIDs{IDs: ids}
	}
	return changes, nil
}

// listPrioritySchemes returns the priority schemes the query selects, such as
// "schemeId=10001".
func listPrioritySchemes(ctx context.Context, client *atlassian.Client, query string) ([]prioritySchemeAPIItem, error) {
	values, err := client.GetAllPages(ctx, prioritySchemesPath+"?"+query)
	if err != nil {
		return nil, err
	}
	items := make([]prioritySchemeAPIItem, 0, len(values))
	for _, raw := range values {
		var item prioritySchemeAPIItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("decoding priority scheme: %w", err)
		}
		items = append(items, item)
	}
	return items, nil
}

// readPrioritySchemeRefs returns the IDs in a list of a priority scheme,
// "priorities" or "projects", sorted.
func readPrioritySchemeRefs(ctx context.Context, client *atlassian.Client, id, list string) ([]string, error) {
	values, err := client.GetAllPages(ctx, prioritySchemePath(id)+"/"+list)
	if err != nil {
		return nil, fmt.Errorf("reading the %s of priority scheme %s: %w", list, id, err)
	}
	ids := make([]string, 0, len(values))
	for _, raw := range values {
		var ref prioritySchemeAPIRef
		if err := json.Unmarshal(raw, &ref); err != nil {
			return nil, fmt.Errorf("decoding the %s of priority scheme %s: %w", list, id, err)
		}
		ids = append(ids, ref.ID.String())
	}
	sort.Strings(ids)
	return ids, nil
}

// prioritySchemeDetailsOf reads the priorities and projects of a listed scheme.
func prioritySchemeDetailsOf(ctx context.Context, client *atlassian.Client, item prioritySchemeAPIItem) (*prioritySchemeDetails, error) {
	id := item.ID.String()
	priorities, err := readPrioritySchemeRefs(ctx, client, id, "priorities")
	if err != nil {
		return nil, err
	}
	projects, err := readPrioritySchemeRefs(ctx, client, id, "projects")
	if err != nil {
		return nil, err
	}
	return &prioritySchemeDetails{
		ID:                id,
		Name:              item.Name,
		Description:       item.Description,
		DefaultPriorityID: item.DefaultPriorityID.String(),
		IsDefault:         item.isDefault(),
		PriorityIDs:       priorities,
		ProjectIDs:        projects,
	}, nil
}

// readPriorityScheme returns the priority scheme with the ID, or nil when
// Jira does not have it.
func readPriorityScheme(ctx context.Context, client *atlassian.Client, id string) (*prioritySchemeDetails, error) {
	items, err := listPrioritySchemes(ctx, client, "schemeId="+atlassian.QueryEscape(id))
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID.String() == id {
			return prioritySchemeDetailsOf(ctx, client, item)
		}
	}
	return nil, nil
}

// defaultPriorityScheme returns Jira's default priority scheme, which
// projects without another scheme use and every new priority joins.
func defaultPriorityScheme(ctx context.Context, client *atlassian.Client) (prioritySchemeAPIItem, error) {
	items, err := listPrioritySchemes(ctx, client, "onlyDefault=true")
	if err != nil {
		return prioritySchemeAPIItem{}, fmt.Errorf("finding the default priority scheme: %w", err)
	}
	for _, item := range items {
		if item.isDefault() {
			return item, nil
		}
	}
	return prioritySchemeAPIItem{}, fmt.Errorf("finding the default priority scheme: Jira lists none")
}

// defaultPrioritySchemePriorities returns the priorities of Jira's default
// priority scheme, which a project gets when it leaves a scheme.
func defaultPrioritySchemePriorities(ctx context.Context, client *atlassian.Client) ([]string, error) {
	item, err := defaultPriorityScheme(ctx, client)
	if err != nil {
		return nil, err
	}
	return readPrioritySchemeRefs(ctx, client, item.ID.String(), "priorities")
}

// prioritiesNeedingMapping asks Jira which priorities need an "in" mapping
// when the scheme adds and removes the priorities and adds the projects. It
// returns them as "ID (name)", keyed by ID.
func prioritiesNeedingMapping(ctx context.Context, client *atlassian.Client, schemeID string,
	addPriorities, removePriorities, addProjects []string) (map[string]string, error) {
	scheme, err := strconv.ParseInt(schemeID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("priority scheme ID %q is not a number", schemeID)
	}
	body := prioritySchemeMappingsRequest{SchemeID: scheme, MaxResults: 50}
	if body.Priorities.Add, err = parseIDs(addPriorities); err != nil {
		return nil, err
	}
	if body.Priorities.Remove, err = parseIDs(removePriorities); err != nil {
		return nil, err
	}
	if body.Projects.Add, err = parseIDs(addProjects); err != nil {
		return nil, err
	}

	needed := map[string]string{}
	for page := 0; page < atlassian.MaxPages; page++ {
		var result struct {
			IsLast bool                   `json:"isLast"`
			Values []prioritySchemeAPIRef `json:"values"`
		}
		if err := client.Post(ctx, prioritySchemesPath+"/mappings", body, &result, atlassian.Idempotent()); err != nil {
			return nil, fmt.Errorf("asking Jira which priorities need a mapping: %w", err)
		}
		for _, priority := range result.Values {
			needed[priority.ID.String()] = fmt.Sprintf("%s (%s)", priority.ID, priority.Name)
		}
		if result.IsLast || len(result.Values) == 0 {
			return needed, nil
		}
		body.StartAt += len(result.Values)
	}
	return nil, fmt.Errorf("asking Jira which priorities need a mapping: more than %d pages", atlassian.MaxPages)
}

// updatePriorityScheme gives the scheme the wanted values in one update,
// and waits for the task that moves issues to their new priorities. When
// the update removes priorities or adds projects, it asks Jira which
// priorities need an "in" mapping, and fails before changing anything when
// inMappings lacks one. When it removes projects, it sends the outMappings
// entries for priorities of the scheme that the default priority scheme
// lacks. It returns the configured mappings it did not send, as "in: ID" and
// "out: ID".
func updatePriorityScheme(ctx context.Context, client *atlassian.Client, current *prioritySchemeDetails,
	want prioritySchemeWant, inMappings, outMappings map[string]string) ([]string, error) {
	addPriorities, removePriorities := diffIDs(current.PriorityIDs, want.PriorityIDs)
	addProjects, removeProjects := diffIDs(current.ProjectIDs, want.ProjectIDs)

	defaultPriority, err := strconv.ParseInt(want.DefaultPriorityID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("default priority ID %q is not a number", want.DefaultPriorityID)
	}
	body := prioritySchemeUpdateRequest{
		Name:              want.Name,
		Description:       want.Description,
		DefaultPriorityID: defaultPriority,
	}
	if body.Priorities, err = changeIDs(addPriorities, removePriorities); err != nil {
		return nil, err
	}
	if body.Projects, err = changeIDs(addProjects, removeProjects); err != nil {
		return nil, err
	}

	sentIn, sentOut := map[string]bool{}, map[string]bool{}
	if len(removePriorities) > 0 || len(addProjects) > 0 {
		needed, err := prioritiesNeedingMapping(ctx, client, current.ID, addPriorities, removePriorities, addProjects)
		if err != nil {
			return nil, err
		}
		in, missing := map[string]int64{}, []string{}
		for id, label := range needed {
			target, ok := inMappings[id]
			if !ok {
				missing = append(missing, label)
				continue
			}
			n, err := strconv.ParseInt(target, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("in_mappings: priority ID %q is not a number", target)
			}
			in[id] = n
			sentIn[id] = true
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			return nil, &missingPriorityMappingsError{priorities: missing}
		}
		body.Mappings = map[string]map[string]int64{"in": in}
	}
	if len(removeProjects) > 0 {
		out := map[string]int64{}
		if len(outMappings) > 0 {
			defaultPriorities, err := defaultPrioritySchemePriorities(ctx, client)
			if err != nil {
				return nil, err
			}
			for id, target := range outMappings {
				if !slices.Contains(current.PriorityIDs, id) || slices.Contains(defaultPriorities, id) {
					continue
				}
				n, err := strconv.ParseInt(target, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("out_mappings: priority ID %q is not a number", target)
				}
				out[id] = n
				sentOut[id] = true
			}
		}
		if body.Mappings == nil {
			body.Mappings = map[string]map[string]int64{}
		}
		body.Mappings["out"] = out
	}

	var result struct {
		Task *jiraTaskRef `json:"task"`
	}
	if err := client.Put(ctx, prioritySchemePath(current.ID), body, &result); err != nil {
		return nil, err
	}
	if result.Task != nil && result.Task.ID != "" {
		if err := client.WaitForTask(ctx, result.Task.ID); err != nil {
			return nil, fmt.Errorf("moving issues to their new priorities: %w", err)
		}
	}

	var unused []string
	for id := range inMappings {
		if !sentIn[id] {
			unused = append(unused, "in: "+id)
		}
	}
	for id := range outMappings {
		if !sentOut[id] {
			unused = append(unused, "out: "+id)
		}
	}
	sort.Strings(unused)
	return unused, nil
}

// createPriorityScheme creates a scheme with the wanted name, description
// and priorities, and no projects, and returns its ID.
func createPriorityScheme(ctx context.Context, client *atlassian.Client, want prioritySchemeWant) (string, error) {
	defaultPriority, err := strconv.ParseInt(want.DefaultPriorityID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("default priority ID %q is not a number", want.DefaultPriorityID)
	}
	priorities, err := parseIDs(want.PriorityIDs)
	if err != nil {
		return "", err
	}
	var result struct {
		ID   json.Number  `json:"id"`
		Task *jiraTaskRef `json:"task"`
	}
	body := prioritySchemeCreateRequest{
		Name:              want.Name,
		Description:       want.Description,
		DefaultPriorityID: defaultPriority,
		PriorityIDs:       priorities,
	}
	if err := client.Post(ctx, prioritySchemesPath, body, &result); err != nil {
		return "", err
	}
	if result.ID == "" {
		return "", fmt.Errorf("the answer to the create has no priority scheme ID")
	}
	if result.Task != nil && result.Task.ID != "" {
		if err := client.WaitForTask(ctx, result.Task.ID); err != nil {
			return result.ID.String(), fmt.Errorf("waiting for the new priority scheme: %w", err)
		}
	}
	return result.ID.String(), nil
}
