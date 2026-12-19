package jira_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// membershipUsers have an account ID with a colon, as Atlassian's newer ones do.
func membershipUsers() []jira.FakeUser {
	return []jira.FakeUser{
		{AccountID: "557058:u1", DisplayName: "User One", Email: "one@example.com"},
		{AccountID: "u2", DisplayName: "User Two"},
		{AccountID: "u3", DisplayName: "User Three", Inactive: true},
	}
}

func groupMembershipConfig(groupID, accountID string) string {
	return fmt.Sprintf(`
resource "atlassian_jira_group_membership" "test" {
  group_id   = %q
  account_id = %q
}
`, groupID, accountID)
}

// checkFakeMembers checks a group's members on the fake site.
func checkFakeMembers(f *jira.FakeJiraUsers, groupID string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, ok := f.Members(groupID)
		if !ok {
			return fmt.Errorf("group %s does not exist", groupID)
		}
		want = slices.Clone(want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("group %s has members %v, want %v", groupID, got, want)
		}
		return nil
	}
}

func TestAccGroupMembershipResource_basic(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1", "u2")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			// Only the managed member leaves.
			return checkFakeMembers(f, "g1", "u2")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: groupMembershipConfig("g1", "557058:u1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "id", "g1/557058:u1"),
					resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "group_id", "g1"),
					resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "account_id", "557058:u1"),
					checkFakeMembers(f, "g1", "557058:u1", "u2"),
				),
			},
			{
				ResourceName:      "atlassian_jira_group_membership.test",
				ImportState:       true,
				ImportStateId:     "g1/557058:u1",
				ImportStateVerify: true,
			},
			{
				// Moving the membership to another user replaces it.
				Config: groupMembershipConfig("g1", "u3"),
				Check:  checkFakeMembers(f, "g1", "u2", "u3"),
			},
		},
	})
}

// A user who is already a member is taken over without an add.
func TestAccGroupMembershipResource_alreadyMember(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1", "557058:u1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			return checkFakeMembers(f, "g1")(s)
		},
		Steps: []resource.TestStep{
			{
				Config: groupMembershipConfig("g1", "557058:u1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "id", "g1/557058:u1"),
					checkFakeMembers(f, "g1", "557058:u1"),
					func(*terraform.State) error {
						if got := f.Writes(); len(got) != 0 {
							return fmt.Errorf("writes %v, want none", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// A deactivated member stays a member; reading it must not show it gone.
func TestAccGroupMembershipResource_deactivatedMemberOnLaterPage(t *testing.T) {
	users := membershipUsers()
	var members []string
	for i := range 75 {
		id := fmt.Sprintf("filler-%02d", i)
		users = append(users, jira.FakeUser{AccountID: id, DisplayName: id})
		members = append(members, id)
	}
	f := jira.NewFakeJiraUsers(t, users...)
	f.AddGroup("g1", members...)
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// u3 is deactivated and lands on the second page.
				Config: groupMembershipConfig("g1", "u3"),
				Check:  resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "id", "g1/u3"),
			},
			{
				Config:   groupMembershipConfig("g1", "u3"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccGroupMembershipResource_removedOutOfBand(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: groupMembershipConfig("g1", "u2"),
				Check: func(*terraform.State) error {
					f.RemoveMember("g1", "u2")
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
			{
				// The next apply adds the user again.
				Config: groupMembershipConfig("g1", "u2"),
				Check:  checkFakeMembers(f, "g1", "u2"),
			},
		},
	})
}

func TestAccGroupMembershipResource_groupDeletedOutOfBand(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: groupMembershipConfig("g1", "u2"),
				Check: func(*terraform.State) error {
					f.DeleteGroup("g1")
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
			{
				// The membership left the state with the group; creating it
				// again finds no group.
				Config:      groupMembershipConfig("g1", "u2"),
				ExpectError: regexp.MustCompile(`(?s)Error adding user to group.*no group with this ID\s+exists`),
			},
		},
	})
}

func TestAccGroupMembershipResource_refused(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1")
	f.RefuseWrites("g1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      groupMembershipConfig("g1", "u2"),
				ExpectError: regexp.MustCompile(`(?s)Error adding user to group.*403.*identity provider`),
			},
		},
	})
}

func TestAccGroupMembershipResource_importInvalidID(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1", "u2")
	setFakeSite(t, f.URL())

	for _, id := range []string{"g1", "g1/", "/u2", "g1/u2/extra"} {
		t.Run(id, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:        groupMembershipConfig("g1", "u2"),
						ResourceName:  "atlassian_jira_group_membership.test",
						ImportState:   true,
						ImportStateId: id,
						ExpectError:   regexp.MustCompile(`Expected \{group_id\}/\{account_id\}`),
					},
				},
			})
		})
	}
}

// Importing a membership that does not exist fails rather than inventing one.
func TestAccGroupMembershipResource_importNotMember(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, membershipUsers()...)
	f.AddGroup("g1")
	setFakeSite(t, f.URL())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        groupMembershipConfig("g1", "u2"),
				ResourceName:  "atlassian_jira_group_membership.test",
				ImportState:   true,
				ImportStateId: "g1/u2",
				ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
			},
		},
	})
}
