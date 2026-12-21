package jira_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

// userLookupUsers have names and email addresses that start alike, as Jira's
// user search matches the start of either.
func userLookupUsers() []jira.FakeUser {
	return []jira.FakeUser{
		{AccountID: "acc-jane", DisplayName: "Jane Doe", Email: "jane@example.com"},
		{AccountID: "acc-jane-au", DisplayName: "Jane Doerr", Email: "jane@example.com.au"},
		{AccountID: "557058:hidden", DisplayName: "Hidden Email", Email: "hidden@example.com", EmailHidden: true},
		{AccountID: "acc-sam-1", DisplayName: "Sam Lee", Email: "sam.lee@example.com"},
		{AccountID: "acc-sam-2", DisplayName: "sam lee", Email: "slee@example.com"},
		{AccountID: "acc-bot", DisplayName: "Release Bot", AccountType: "app"},
	}
}

func setFakeSite(t *testing.T, url string) {
	t.Helper()
	t.Setenv("ATLASSIAN_URL", url)
	t.Setenv("ATLASSIAN_USER", "test@example.com")
	t.Setenv("ATLASSIAN_TOKEN", "test-token")
}

func TestAccUserDataSource_byEmail(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The search also finds jane@example.com.au; only the exact
				// address counts, ignoring case.
				Config: `data "atlassian_jira_user" "test" { email = "JANE@example.com" }`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "account_id", "acc-jane"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "display_name", "Jane Doe"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "email", "JANE@example.com"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "account_type", "atlassian"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "active", "true"),
				),
			},
		},
	})
}

func TestAccUserDataSource_byDisplayName(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
data "atlassian_jira_user" "jane" { display_name = "jane doe" }
data "atlassian_jira_user" "hidden" { display_name = "Hidden Email" }
data "atlassian_jira_user" "bot" { display_name = "Release Bot" }
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_user.jane", "account_id", "acc-jane"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.jane", "display_name", "jane doe"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.jane", "email", "jane@example.com"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.hidden", "account_id", "557058:hidden"),
					resource.TestCheckNoResourceAttr("data.atlassian_jira_user.hidden", "email"),
					resource.TestCheckResourceAttr("data.atlassian_jira_user.bot", "account_type", "app"),
				),
			},
		},
	})
}

func TestAccUserDataSource_hiddenEmail(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_user" "test" { email = "hidden@example.com" }`,
				ExpectError: regexp.MustCompile(`(?s)No user with the email "hidden@example.com".*found 1 user\(s\) whose email\s+address Jira hides.*display_name`),
			},
		},
	})
}

func TestAccUserDataSource_notFound(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// "Jane" starts two display names but is neither of them.
				Config:      `data "atlassian_jira_user" "test" { display_name = "Jane" }`,
				ExpectError: regexp.MustCompile(`(?s)No user with the display name "Jane".*Browse users and\s+groups`),
			},
		},
	})
}

func TestAccUserDataSource_ambiguous(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_user" "test" { display_name = "Sam Lee" }`,
				ExpectError: regexp.MustCompile(`(?s)2 users have the display name "Sam Lee": acc-sam-1 \(Sam\s+Lee\),\s+acc-sam-2\s+\(sam\s+lee\)`),
			},
		},
	})
}

func TestAccUserDataSource_exactlyOneOf(t *testing.T) {
	f := jira.NewFakeJiraUsers(t, userLookupUsers()...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_user" "test" {}`,
				ExpectError: regexp.MustCompile(`(?s)Missing Attribute Configuration.*\[email,display_name\]`),
			},
			{
				Config: `
data "atlassian_jira_user" "test" {
  email        = "jane@example.com"
  display_name = "Jane Doe"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Combination.*\[email,display_name\]`),
			},
		},
	})
	if n := f.Searches(); n != 0 {
		t.Fatalf("an invalid configuration searched %d times", n)
	}
}

// Jira's search pages can be shorter than asked for without being the last, so
// the lookup must page until an empty page.
func TestAccUserDataSource_paging(t *testing.T) {
	var users []jira.FakeUser
	for i := 1; i <= 120; i++ {
		users = append(users, jira.FakeUser{AccountID: fmt.Sprintf("acc-pat-%03d", i), DisplayName: fmt.Sprintf("Pat %03d", i)})
	}
	f := jira.NewFakeJiraUsers(t, users...)
	f.LimitSearchPages(20)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `data "atlassian_jira_user" "test" { display_name = "Pat 117" }`,
				Check:  resource.TestCheckResourceAttr("data.atlassian_jira_user.test", "account_id", "acc-pat-117"),
			},
		},
	})
}

// Jira's search stops at the thousandth user, which can hide an exact match;
// the error says so.
func TestAccUserDataSource_searchLimit(t *testing.T) {
	var users []jira.FakeUser
	for i := 1; i <= 1005; i++ {
		users = append(users, jira.FakeUser{AccountID: fmt.Sprintf("acc-alex-%04d", i), DisplayName: fmt.Sprintf("Alex %04d", i)})
	}
	users = append(users, jira.FakeUser{AccountID: "acc-alex", DisplayName: "Alex"})
	f := jira.NewFakeJiraUsers(t, users...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_user" "test" { display_name = "Alex" }`,
				ExpectError: regexp.MustCompile(`(?s)No user with the display name "Alex".*stops at 1000 users`),
			},
		},
	})
}

// A single exact display-name match is not unique when the search stopped at
// Jira's limit: another user past it may have the same name.
func TestAccUserDataSource_searchLimitOneMatch(t *testing.T) {
	users := []jira.FakeUser{{AccountID: "acc-alex", DisplayName: "Alex"}}
	for i := 1; i <= 1005; i++ {
		users = append(users, jira.FakeUser{AccountID: fmt.Sprintf("acc-alex-%04d", i), DisplayName: fmt.Sprintf("Alex %04d", i)})
	}
	users = append(users, jira.FakeUser{AccountID: "acc-alex-2", DisplayName: "Alex"})
	f := jira.NewFakeJiraUsers(t, users...)
	setFakeSite(t, f.URL())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "atlassian_jira_user" "test" { display_name = "Alex" }`,
				ExpectError: regexp.MustCompile(`(?s)Only acc-alex \(Alex\) has the display name "Alex".*another user may have`),
			},
		},
	})
}
