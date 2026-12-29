package jira_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func init() {
	resource.AddTestSweepers("atlassian_jira_group_membership", &resource.Sweeper{
		Name: "atlassian_jira_group_membership",
		F:    sweepGroupMemberships,
	})
}

// sweepGroupMemberships removes every member of the test groups. Deleting a
// group drops its members too; this sweeper runs first so a group that cannot
// be deleted holds no test memberships.
func sweepGroupMemberships(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}

	ctx := context.Background()
	groups, err := client.GetAllPages(ctx, "/rest/api/3/group/bulk")
	if err != nil {
		return fmt.Errorf("listing groups for sweep: %w", err)
	}

	for _, raw := range groups {
		var group struct {
			GroupID string `json:"groupId"`
			Name    string `json:"name"`
		}
		if err := json.Unmarshal(raw, &group); err != nil || !strings.HasPrefix(group.Name, "tf-acc-test-") {
			continue
		}

		members, status, err := client.GetAllPagesWithStatus(ctx,
			"/rest/api/3/group/member?groupId="+atlassian.QueryEscape(group.GroupID)+"&includeInactiveUsers=true")
		if err != nil {
			fmt.Printf("[WARN] Failed to list the members of group %q (%s): %s\n", group.Name, group.GroupID, err)
			continue
		}
		if status == http.StatusNotFound {
			continue
		}
		for _, rawMember := range members {
			var member struct {
				AccountID string `json:"accountId"`
			}
			if err := json.Unmarshal(rawMember, &member); err != nil || member.AccountID == "" {
				continue
			}
			if _, err := client.DeleteWithStatus(ctx, testGroupMemberPath(group.GroupID, member.AccountID)); err != nil {
				fmt.Printf("[WARN] Failed to remove %s from group %q: %s\n", member.AccountID, group.Name, err)
			}
		}
	}

	return nil
}

// TestIntegrationGroupMembership_basic looks up the account the tests run as,
// by email and by display name, adds it to a group the test creates, imports
// the membership, and removes it again.
func TestIntegrationGroupMembership_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	me := testIntegrationCurrentUser(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckGroupDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testIntegrationGroupMembershipConfig(rName, me.Email, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_user.by_email", "account_id", me.AccountID),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.by_email", "display_name", me.DisplayName),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.by_email", "active", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.by_name", "account_id", me.AccountID),
					resource.TestCheckResourceAttrPair(
						"atlassian_jira_group_membership.test", "group_id",
						"atlassian_jira_group.test", "group_id"),
					resource.TestCheckResourceAttr("atlassian_jira_group_membership.test", "account_id", me.AccountID),
					testCheckGroupMember("atlassian_jira_group.test", me.AccountID, true),
				),
			},
			{
				ResourceName:      "atlassian_jira_group_membership.test",
				ImportState:       true,
				ImportStateIdFunc: testGroupMembershipImportID("atlassian_jira_group_membership.test"),
				ImportStateVerify: true,
			},
			{
				// Dropping the membership removes the user and keeps the group.
				Config: testIntegrationGroupMembershipConfig(rName, me.Email, false),
				Check:  testCheckGroupMember("atlassian_jira_group.test", me.AccountID, false),
			},
		},
	})
}

// TestIntegrationGroupMembership_existing takes over a membership that exists
// before the resource does, and logs what Jira answers to adding a member twice
// and removing a non-member, which the provider does not rely on.
func TestIntegrationGroupMembership_existing(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	me := testIntegrationCurrentUser(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckGroupDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`resource "atlassian_jira_group" "test" { name = %q }`, rName),
				Check:  testAddGroupMemberOutOfBand(t, "atlassian_jira_group.test", me.AccountID),
			},
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_group" "test" { name = %q }

resource "atlassian_jira_group_membership" "test" {
  group_id   = atlassian_jira_group.test.group_id
  account_id = %q
}
`, rName, me.AccountID),
				Check: testCheckGroupMember("atlassian_jira_group.test", me.AccountID, true),
			},
			{
				Config: fmt.Sprintf(`resource "atlassian_jira_group" "test" { name = %q }`, rName),
				Check: resource.ComposeTestCheckFunc(
					testCheckGroupMember("atlassian_jira_group.test", me.AccountID, false),
					testLogRemoveNonMember(t, "atlassian_jira_group.test", me.AccountID),
				),
			},
		},
	})
}

func TestIntegrationGroupMembership_disappears(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	me := testIntegrationCurrentUser(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckGroupDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_group" "test" { name = %q }

resource "atlassian_jira_group_membership" "test" {
  group_id   = atlassian_jira_group.test.group_id
  account_id = %q
}
`, rName, me.AccountID),
				Check: resource.ComposeTestCheckFunc(
					testCheckGroupMember("atlassian_jira_group.test", me.AccountID, true),
					testRemoveGroupMemberOutOfBand("atlassian_jira_group.test", me.AccountID),
				),
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestIntegrationGroupMembers_basic manages all the members of a group the test
// creates: the account the tests run as, then no one, then that account again.
func TestIntegrationGroupMembers_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")
	me := testIntegrationCurrentUser(t)

	config := func(accountIDs string) string {
		return fmt.Sprintf(`
resource "atlassian_jira_group" "test" { name = %q }

resource "atlassian_jira_group_members" "test" {
  group_id    = atlassian_jira_group.test.group_id
  account_ids = %s
}
`, rName, accountIDs)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckGroupDestroyed,
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf("[%q]", me.AccountID)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "account_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("atlassian_jira_group_members.test", "account_ids.*", me.AccountID),
					testCheckGroupMember("atlassian_jira_group.test", me.AccountID, true),
				),
			},
			{
				ResourceName:      "atlassian_jira_group_members.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: config("[]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("atlassian_jira_group_members.test", "account_ids.#", "0"),
					testCheckGroupMember("atlassian_jira_group.test", me.AccountID, false),
				),
			},
			{
				// A member added outside Terraform is removed again.
				PreConfig: func() { testAddGroupMemberByName(t, rName, me.AccountID) },
				Config:    config("[]"),
				Check:     testCheckGroupMember("atlassian_jira_group.test", me.AccountID, false),
			},
		},
	})
}

type testIntegrationUser struct {
	AccountID   string
	DisplayName string
	Email       string
}

// testIntegrationCurrentUser returns the account the tests run as. Its email
// address is ATLASSIAN_USER when Jira does not return it.
func testIntegrationCurrentUser(t *testing.T) testIntegrationUser {
	t.Helper()
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client to look up the current user: %s", err)
	}
	var myself struct {
		AccountID    string `json:"accountId"`
		DisplayName  string `json:"displayName"`
		EmailAddress string `json:"emailAddress"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/myself", &myself); err != nil {
		t.Fatalf("fetching the current user: %s", err)
	}
	email := myself.EmailAddress
	if email == "" {
		email = os.Getenv("ATLASSIAN_USER")
	}
	return testIntegrationUser{AccountID: myself.AccountID, DisplayName: myself.DisplayName, Email: email}
}

func testIntegrationGroupMembershipConfig(groupName, email string, withMembership bool) string {
	config := fmt.Sprintf(`
resource "atlassian_jira_group" "test" { name = %q }

data "atlassian_jira_user" "by_email" {
  email = %q
}

data "atlassian_jira_user" "by_name" {
  display_name = data.atlassian_jira_user.by_email.display_name
}
`, groupName, email)
	if withMembership {
		config += `
resource "atlassian_jira_group_membership" "test" {
  group_id   = atlassian_jira_group.test.group_id
  account_id = data.atlassian_jira_user.by_email.account_id
}
`
	}
	return config
}

func testGroupMemberPath(groupID, accountID string) string {
	return "/rest/api/3/group/user?groupId=" + atlassian.QueryEscape(groupID) + "&accountId=" + atlassian.QueryEscape(accountID)
}

func testGroupMembershipImportID(resourceAddr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceAddr]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceAddr)
		}
		return rs.Primary.Attributes["group_id"] + "/" + rs.Primary.Attributes["account_id"], nil
	}
}

// testGroupIDFromState returns the group_id of a group resource in the state.
func testGroupIDFromState(s *terraform.State, groupAddr string) (string, error) {
	rs, ok := s.RootModule().Resources[groupAddr]
	if !ok {
		return "", fmt.Errorf("resource %s not found in state", groupAddr)
	}
	return rs.Primary.Attributes["group_id"], nil
}

// testIsGroupMember asks Jira whether the account is a member of the group.
func testIsGroupMember(ctx context.Context, client *atlassian.Client, groupID, accountID string) (bool, error) {
	values, status, err := client.GetAllPagesWithStatus(ctx,
		"/rest/api/3/group/member?groupId="+atlassian.QueryEscape(groupID)+"&includeInactiveUsers=true")
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound {
		return false, fmt.Errorf("group %s not found", groupID)
	}
	var ids []string
	for _, raw := range values {
		var member struct {
			AccountID string `json:"accountId"`
		}
		if err := json.Unmarshal(raw, &member); err != nil {
			return false, err
		}
		ids = append(ids, member.AccountID)
	}
	return slices.Contains(ids, accountID), nil
}

const (
	groupMemberSettleTimeout = time.Minute
	groupMemberSettlePoll    = 2 * time.Second
	// groupMemberSettleReads is how many answers in a row must agree. One
	// answer is not enough: Jira has said a removed member was gone, then
	// listed them again on the provider's next reads.
	groupMemberSettleReads = 5
)

// testWaitGroupMember waits until Jira agrees whether the account is a member
// of the group, groupMemberSettleReads times in a row: Jira's groups are
// eventually consistent.
func testWaitGroupMember(client *atlassian.Client, groupID, accountID string, want bool) error {
	deadline := time.Now().Add(groupMemberSettleTimeout)
	agreed := 0
	for {
		got, err := testIsGroupMember(context.Background(), client, groupID, accountID)
		if err != nil {
			return fmt.Errorf("checking the members of group %s: %w", groupID, err)
		}
		if got == want {
			agreed++
		} else {
			agreed = 0
		}
		if agreed == groupMemberSettleReads {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %s, Jira had not answered %d times in a row that user %s is a member of group %s: %t (last answer: %t)",
				groupMemberSettleTimeout, groupMemberSettleReads, accountID, groupID, want, got)
		}
		time.Sleep(groupMemberSettlePoll)
	}
}

func testCheckGroupMember(groupAddr, accountID string, want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		groupID, err := testGroupIDFromState(s, groupAddr)
		if err != nil {
			return err
		}
		client, err := testutil.SweepClient()
		if err != nil {
			return fmt.Errorf("creating client: %w", err)
		}
		return testWaitGroupMember(client, groupID, accountID, want)
	}
}

// testAddGroupMemberOutOfBand adds the user to the group, then adds them again
// and logs Jira's answer to the second add.
func testAddGroupMemberOutOfBand(t *testing.T, groupAddr, accountID string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		groupID, err := testGroupIDFromState(s, groupAddr)
		if err != nil {
			return err
		}
		client, err := testutil.SweepClient()
		if err != nil {
			return fmt.Errorf("creating client: %w", err)
		}
		if err := testPostGroupMember(client, groupID, accountID); err != nil {
			return fmt.Errorf("adding %s to group %s out of band: %w", accountID, groupID, err)
		}
		if err := testWaitGroupMember(client, groupID, accountID, true); err != nil {
			return err
		}
		if err := testPostGroupMember(client, groupID, accountID); err != nil {
			t.Logf("Jira's answer to adding a member again: %s", err)
		} else {
			t.Logf("Jira accepts adding a member again")
		}
		return nil
	}
}

func testPostGroupMember(client *atlassian.Client, groupID, accountID string) error {
	return client.Post(context.Background(),
		"/rest/api/3/group/user?groupId="+atlassian.QueryEscape(groupID),
		map[string]string{"accountId": accountID}, nil)
}

// testAddGroupMemberByName adds the user to the group with the given name.
func testAddGroupMemberByName(t *testing.T, groupName, accountID string) {
	t.Helper()
	client, err := testutil.SweepClient()
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	var group struct {
		GroupID string `json:"groupId"`
	}
	if err := client.Get(context.Background(), "/rest/api/3/group?groupname="+atlassian.QueryEscape(groupName), &group); err != nil {
		t.Fatalf("looking up group %s: %s", groupName, err)
	}
	if err := testPostGroupMember(client, group.GroupID, accountID); err != nil {
		t.Fatalf("adding %s to group %s out of band: %s", accountID, groupName, err)
	}
	if err := testWaitGroupMember(client, group.GroupID, accountID, true); err != nil {
		t.Fatal(err)
	}
}

func testRemoveGroupMemberOutOfBand(groupAddr, accountID string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		groupID, err := testGroupIDFromState(s, groupAddr)
		if err != nil {
			return err
		}
		client, err := testutil.SweepClient()
		if err != nil {
			return fmt.Errorf("creating client: %w", err)
		}
		if err := client.Delete(context.Background(), testGroupMemberPath(groupID, accountID)); err != nil {
			return fmt.Errorf("removing %s from group %s out of band: %w", accountID, groupID, err)
		}
		return testWaitGroupMember(client, groupID, accountID, false)
	}
}

// testLogRemoveNonMember logs Jira's answer to removing a user who is not a member.
func testLogRemoveNonMember(t *testing.T, groupAddr, accountID string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		groupID, err := testGroupIDFromState(s, groupAddr)
		if err != nil {
			return err
		}
		client, err := testutil.SweepClient()
		if err != nil {
			return fmt.Errorf("creating client: %w", err)
		}
		status, err := client.DeleteWithStatus(context.Background(), testGroupMemberPath(groupID, accountID))
		t.Logf("Jira's answer to removing a non-member: status %d, error %v", status, err)
		return nil
	}
}
