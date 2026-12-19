package jira_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func groupMembersConfig(groupID string, accountIDs ...string) string {
	quoted := make([]string, 0, len(accountIDs))
	for _, id := range accountIDs {
		quoted = append(quoted, fmt.Sprintf("%q", id))
	}
	return fmt.Sprintf(`
resource "atlassian_jira_group_members" "test" {
  group_id    = %q
  account_ids = [%s]
}
`, groupID, strings.Join(quoted, ", "))
}

func groupMembersUsers() []jira.FakeUser {
	return []jira.FakeUser{
		{AccountID: "557058:u1", DisplayName: "User One"},
		{AccountID: "u2", DisplayName: "User Two"},
		{AccountID: "u3", DisplayName: "User Three", Inactive: true},
		{AccountID: "u4", DisplayName: "User Four", AccountType: "app"},
	}
}

func TestAccGroupMembersResource_basic(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, groupMembersUsers()...)
	// u3 is deactivated and u4 an app: both are members, so both go.
	f.AddGroup("g1", "u2", "u3", "u4")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return checkFakeMembers(f, "g1")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: groupMembersConfig("g1", "557058:u1", "u2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "id", "g1"),
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "account_ids.#", "2"),
					resource.TestCheckTypeSetElemAttr("atlassian_jira_group_members.test", "account_ids.*", "557058:u1"),
					resource.TestCheckTypeSetElemAttr("atlassian_jira_group_members.test", "account_ids.*", "u2"),
					checkFakeMembers(f, "g1", "557058:u1", "u2"),
				),
			},
			{
				ResourceName:      "atlassian_jira_group_members.test",
				ImportState:       true,
				ImportStateId:     "g1",
				ImportStateVerify: true,
			},
			{
				Config: groupMembersConfig("g1", "u2", "u3"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "account_ids.#", "2"),
					checkFakeMembers(f, "g1", "u2", "u3"),
				),
			},
			{
				// A member added outside Terraform is removed again.
				PreConfig: func() { f.AddMember("g1", "u4") },
				Config:    groupMembersConfig("g1", "u2", "u3"),
				Check:     checkFakeMembers(f, "g1", "u2", "u3"),
			},
			{
				// A member removed outside Terraform is added again.
				PreConfig: func() { f.RemoveMember("g1", "u2") },
				Config:    groupMembersConfig("g1", "u2", "u3"),
				Check:     checkFakeMembers(f, "g1", "u2", "u3"),
			},
		},
	})
}

func TestAccGroupMembersResource_empty(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, groupMembersUsers()...)
	f.AddGroup("g1", "u2", "u4")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return checkFakeMembers(f, "g1")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: groupMembersConfig("g1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "account_ids.#", "0"),
					checkFakeMembers(f, "g1"),
				),
			},
		},
	})
}

// An apply that stopped half way finishes on the next one: the resource works
// from the group's members, not from the state.
func TestAccGroupMembersResource_resumesAfterFailure(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, groupMembersUsers()...)
	f.AddGroup("g1", "u4")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return checkFakeMembers(f, "g1")(s)
		},
		Steps: []resource.TestStep{
			{
				// u1 is added, then the unknown user stops the apply before u4
				// is removed.
				Config:      groupMembersConfig("g1", "557058:u1", "unknown"),
				ExpectError: regexp.MustCompile(`(?s)Error adding user to group.*unknown`),
			},
			{
				Config: groupMembersConfig("g1", "557058:u1", "u2"),
				Check:  checkFakeMembers(f, "g1", "557058:u1", "u2"),
			},
		},
	})
}

func TestAccGroupMembersResource_groupNotFound(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, groupMembersUsers()...)
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      groupMembersConfig("gone", "u2"),
				ExpectError: regexp.MustCompile(`No group with the ID "gone" exists`),
			},
		},
	})
}

func TestAccGroupMembersResource_groupDeletedOutOfBand(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, groupMembersUsers()...)
	f.AddGroup("g1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: groupMembersConfig("g1", "u2"),
				Check: func(*terraform.State) error {
					f.DeleteGroup("g1")
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}
