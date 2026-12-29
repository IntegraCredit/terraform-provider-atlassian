package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// prioritySchemesOfPriority returns the priority schemes that hold the
// priority, as Jira lists them, and false when Jira does not have the
// priority.
func prioritySchemesOfPriority(ctx context.Context, client *atlassian.Client, id string) ([]prioritySchemeAPIRef, bool, error) {
	var result struct {
		Values []struct {
			ID      string `json:"id"`
			Schemes struct {
				Total  int                    `json:"total"`
				Values []prioritySchemeAPIRef `json:"values"`
			} `json:"schemes"`
		} `json:"values"`
	}
	if err := client.Get(ctx, "/rest/api/3/priority/search?expand=schemes&id="+atlassian.QueryEscape(id), &result); err != nil {
		return nil, false, fmt.Errorf("finding the priority schemes of priority %s: %w", id, err)
	}
	for _, priority := range result.Values {
		if priority.ID == id {
			return priority.Schemes.Values, true, nil
		}
	}
	return nil, false, nil
}

// deletePriority deletes the priority. Jira puts every new priority in the
// default priority scheme, and refuses to delete a priority that any scheme
// holds. So the priority first leaves the default scheme, and the issues of
// that scheme's projects that have it get replaceWithID, or the scheme's
// default priority when replaceWithID is empty. It fails before changing
// anything when another scheme holds the priority, and does nothing when
// Jira does not have it.
func deletePriority(ctx context.Context, client *atlassian.Client, id, replaceWithID string) error {
	schemes, found, err := prioritySchemesOfPriority(ctx, client, id)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}

	inDefault := false
	var defaultScheme prioritySchemeAPIItem
	if len(schemes) > 0 {
		if defaultScheme, err = defaultPriorityScheme(ctx, client); err != nil {
			return err
		}
	}
	var others []string
	for _, scheme := range schemes {
		if scheme.ID.String() == defaultScheme.ID.String() {
			inDefault = true
			continue
		}
		others = append(others, fmt.Sprintf("%s (%s)", scheme.ID, scheme.Name))
	}
	if len(others) > 0 {
		return fmt.Errorf("priority %s is still in these priority schemes, and Jira deletes only a priority that "+
			"no scheme but the default one holds; remove it from them first: %s", id, strings.Join(others, ", "))
	}
	if !inDefault {
		_, err = deleteWithTask(ctx, client, priorityPath(id), "the delete")
		return err
	}
	if err := removeFromDefaultPriorityScheme(ctx, client, defaultScheme, id, replaceWithID); err != nil {
		return err
	}
	return deleteMovedPriority(ctx, client, id)
}

// priorityInUseMessage is part of Jira's 409 for the delete of a priority
// that issues have: "Priority is still in use."
const priorityInUseMessage = "is still in use"

// priorityInUseTimeout is how long deleteMovedPriority keeps sending the
// delete that Jira refuses as still in use, and priorityInUsePoll how long it
// waits between tries. Tests shorten them.
var (
	priorityInUseTimeout = time.Minute
	priorityInUsePoll    = 5 * time.Second
)

// deleteMovedPriority deletes a priority right after the default scheme's
// task moved its issues to another priority. Jira can refuse the delete as
// still in use for a while after that task ends, so it sends the delete again
// until priorityInUseTimeout has passed. Jira applies nothing when it refuses.
func deleteMovedPriority(ctx context.Context, client *atlassian.Client, id string) error {
	deadline := time.Now().Add(priorityInUseTimeout)
	for {
		status, err := deleteWithTask(ctx, client, priorityPath(id), "the delete")
		if err == nil || status != http.StatusConflict || !strings.Contains(err.Error(), priorityInUseMessage) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("priority %s was still in use %s after its issues moved to another priority; "+
				"issues of projects in Jira's trash keep their priority, so delete those projects for good "+
				"before this one: %w", id, priorityInUseTimeout, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for Jira to see that priority %s is no longer in use: %w", id, ctx.Err())
		case <-time.After(priorityInUsePoll):
		}
	}
}

// removeFromDefaultPriorityScheme takes the priority out of the default
// priority scheme, and waits for the task that gives the issues of the
// scheme's projects their new priority: replaceWithID, or the scheme's
// default priority when it is empty. It sends the "in" mapping only when
// Jira asks for one, and changes nothing else of the scheme.
func removeFromDefaultPriorityScheme(ctx context.Context, client *atlassian.Client, scheme prioritySchemeAPIItem,
	id, replaceWithID string) error {
	schemeID := scheme.ID.String()
	if scheme.DefaultPriorityID.String() == id {
		return fmt.Errorf("priority %s is the default priority of the default priority scheme %q; give that scheme "+
			"another default priority before deleting this one", id, scheme.Name)
	}
	replacement := replaceWithID
	if replacement == "" {
		replacement = scheme.DefaultPriorityID.String()
	}
	if replacement == id {
		return fmt.Errorf("replace_with_id is priority %s itself; name another priority", id)
	}
	priorities, err := readPrioritySchemeRefs(ctx, client, schemeID, "priorities")
	if err != nil {
		return err
	}
	if !slices.Contains(priorities, replacement) {
		return fmt.Errorf("the issues with priority %s would get priority %s, which the default priority scheme %q "+
			"does not hold; set replace_with_id to one of its priorities", id, replacement, scheme.Name)
	}

	priorityID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return fmt.Errorf("priority ID %q is not a number", id)
	}
	replacementID, err := strconv.ParseInt(replacement, 10, 64)
	if err != nil {
		return fmt.Errorf("replace_with_id: priority ID %q is not a number", replacement)
	}
	needed, err := prioritiesNeedingMapping(ctx, client, schemeID, nil, []string{id}, nil)
	if err != nil {
		return err
	}
	body := prioritySchemeRemovalRequest{
		Priorities: prioritySchemeChanges{Remove: &prioritySchemeChangeIDs{IDs: []int64{priorityID}}},
	}
	if _, ok := needed[id]; ok {
		body.Mappings = map[string]map[string]int64{"in": {id: replacementID}}
	}

	var result struct {
		Task *jiraTaskRef `json:"task"`
	}
	if err := client.Put(ctx, prioritySchemePath(schemeID), body, &result); err != nil {
		return fmt.Errorf("removing priority %s from the default priority scheme: %w", id, err)
	}
	if result.Task != nil && result.Task.ID != "" {
		if err := client.WaitForTask(ctx, result.Task.ID); err != nil {
			return fmt.Errorf("moving the issues with priority %s to priority %s: %w", id, replacement, err)
		}
	}
	return nil
}
