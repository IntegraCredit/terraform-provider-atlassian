package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// groupMemberPath is Jira's endpoint for adding a user to a group (POST) and
// removing one (DELETE). Groups are named by ID: Jira lets a group's name change.
func groupMemberPath(groupID string) string {
	return "/rest/api/3/group/user?groupId=" + atlassian.QueryEscape(groupID)
}

// listGroupMembers returns the account IDs of a group's members, deactivated
// users included: they are still members, and leaving them out would show a
// membership as gone. It returns (nil, 404, nil) when the group does not exist.
func listGroupMembers(ctx context.Context, client *atlassian.Client, groupID string) ([]string, int, error) {
	apiPath := "/rest/api/3/group/member?groupId=" + atlassian.QueryEscape(groupID) + "&includeInactiveUsers=true"
	values, status, err := client.GetAllPagesWithStatus(ctx, apiPath)
	if err != nil {
		return nil, status, fmt.Errorf("listing the members of group %s: %w", groupID, err)
	}
	if status == http.StatusNotFound {
		return nil, http.StatusNotFound, nil
	}

	accountIDs := make([]string, 0, len(values))
	for _, raw := range values {
		var member struct {
			AccountID string `json:"accountId"`
		}
		if err := json.Unmarshal(raw, &member); err != nil {
			return nil, status, fmt.Errorf("decoding a member of group %s: %w", groupID, err)
		}
		if member.AccountID != "" && !slices.Contains(accountIDs, member.AccountID) {
			accountIDs = append(accountIDs, member.AccountID)
		}
	}
	return accountIDs, status, nil
}

// groupVisibleWaits are the pauses before each new look for a group that Jira
// does not find. Jira's groups are eventually consistent: a group created a
// moment ago can answer 404, so a membership created in the same apply as its
// group waits for it. Tests shorten them.
var groupVisibleWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// listGroupMembersOnceVisible is listGroupMembers for a group that should exist:
// while Jira answers 404, it looks again after each of groupVisibleWaits.
func listGroupMembersOnceVisible(ctx context.Context, client *atlassian.Client, groupID string) ([]string, int, error) {
	for attempt := 0; ; attempt++ {
		members, status, err := listGroupMembers(ctx, client, groupID)
		if err != nil || status != http.StatusNotFound || attempt == len(groupVisibleWaits) {
			return members, status, err
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(groupVisibleWaits[attempt]):
		}
	}
}

// addGroupMember adds a user to a group, unless they are a member already.
func addGroupMember(ctx context.Context, client *atlassian.Client, groupID, accountID string) error {
	members, status, err := listGroupMembersOnceVisible(ctx, client, groupID)
	if err != nil {
		return fmt.Errorf("adding user %s to group %s: %w", accountID, groupID, err)
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("adding user %s to group %s: no group with this ID exists", accountID, groupID)
	}
	if slices.Contains(members, accountID) {
		return nil
	}
	return postGroupMember(ctx, client, groupID, accountID)
}

// postGroupMember asks Jira to add a user to a group. When Jira refuses, it
// checks the group: a user who is a member anyway counts as added. That covers
// a request that Jira applied before it failed and was then sent again.
func postGroupMember(ctx context.Context, client *atlassian.Client, groupID, accountID string) error {
	body := map[string]string{"accountId": accountID}
	err := client.Post(ctx, groupMemberPath(groupID), body, nil, atlassian.Idempotent())
	if err == nil {
		return nil
	}

	members, status, listErr := listGroupMembers(ctx, client, groupID)
	if listErr == nil && status == http.StatusOK && slices.Contains(members, accountID) {
		return nil
	}
	return fmt.Errorf("adding user %s to group %s: %w", accountID, groupID, err)
}

// removeGroupMember removes a user from a group. A group or user that no longer
// exists counts as removed. When Jira refuses, it checks the group: a user who is
// not a member counts as removed.
func removeGroupMember(ctx context.Context, client *atlassian.Client, groupID, accountID string) error {
	apiPath := groupMemberPath(groupID) + "&accountId=" + atlassian.QueryEscape(accountID)
	// DeleteWithStatus returns no error on 404: the group or the user is gone,
	// and the membership with it.
	_, err := client.DeleteWithStatus(ctx, apiPath)
	if err == nil {
		return nil
	}

	members, status, listErr := listGroupMembers(ctx, client, groupID)
	if listErr == nil && (status == http.StatusNotFound || !slices.Contains(members, accountID)) {
		return nil
	}
	return fmt.Errorf("removing user %s from group %s: %w", accountID, groupID, err)
}
