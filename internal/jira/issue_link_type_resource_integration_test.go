package jira_test

import (
	"context"
	"fmt"
	"net/http"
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
	resource.AddTestSweepers("atlassian_jira_issue_link_type", &resource.Sweeper{
		Name: "atlassian_jira_issue_link_type",
		F:    sweepIssueLinkTypes,
	})
}

func sweepIssueLinkTypes(_ string) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("getting sweep client: %w", err)
	}
	ctx := context.Background()

	var result struct {
		IssueLinkTypes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"issueLinkTypes"`
	}
	if err := client.Get(ctx, "/rest/api/3/issueLinkType", &result); err != nil {
		return fmt.Errorf("listing issue link types for sweep: %w", err)
	}
	for _, linkType := range result.IssueLinkTypes {
		if !strings.HasPrefix(linkType.Name, "tf-acc-test-") {
			continue
		}
		if _, err := client.DeleteWithStatus(ctx, "/rest/api/3/issueLinkType/"+atlassian.PathEscape(linkType.ID)); err != nil {
			fmt.Printf("[WARN] Failed to delete issue link type %q (%s): %s\n", linkType.Name, linkType.ID, err)
		}
	}
	return nil
}

func TestIntegrationIssueLinkTypeResource_basic(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckIssueLinkTypeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_issue_link_type" "test" {
  name    = %q
  inward  = "is needed by"
  outward = "depends on"
}
`, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(issueLinkTypeAddress, "id"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "name", rName),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "inward", "is needed by"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "outward", "depends on"),
				),
			},
			{
				ResourceName:      issueLinkTypeAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_issue_link_type" "test" {
  name    = "%s-upd"
  inward  = "is required by"
  outward = "requires"
}

data "atlassian_jira_issue_link_type" "test" {
  name = atlassian_jira_issue_link_type.test.name
}
`, rName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "name", rName+"-upd"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "inward", "is required by"),
					resource.TestCheckResourceAttr(issueLinkTypeAddress, "outward", "requires"),
					resource.TestCheckResourceAttrPair("data.atlassian_jira_issue_link_type.test", "id", issueLinkTypeAddress, "id"),
					resource.TestCheckResourceAttr("data.atlassian_jira_issue_link_type.test", "inward", "is required by"),
				),
			},
		},
	})
}

func TestIntegrationIssueLinkTypeResource_disappears(t *testing.T) {
	testutil.SkipIfNoAcc(t)
	rName := acctest.RandomWithPrefix("tf-acc-test")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		CheckDestroy:             testCheckIssueLinkTypeDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "atlassian_jira_issue_link_type" "test" {
  name    = %q
  inward  = "is needed by"
  outward = "depends on"
}
`, rName),
				Check: func(s *terraform.State) error {
					client, err := testutil.SweepClient()
					if err != nil {
						return err
					}
					id := s.RootModule().Resources[issueLinkTypeAddress].Primary.ID
					if _, err := client.DeleteWithStatus(context.Background(), "/rest/api/3/issueLinkType/"+atlassian.PathEscape(id)); err != nil {
						return err
					}
					// Otherwise the refresh can still find the link type.
					return testWaitIssueLinkTypeGone(client, id)
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// testCheckIssueLinkTypeDestroyed checks that Jira no longer has the link
// types.
func testCheckIssueLinkTypeDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_issue_link_type" {
			continue
		}
		if err := testWaitIssueLinkTypeGone(client, rs.Primary.ID); err != nil {
			return err
		}
	}
	return nil
}

const (
	issueLinkTypeDisappearTimeout = time.Minute
	issueLinkTypeDisappearPoll    = 2 * time.Second
	// issueLinkTypeGoneReads is how many 404s in a row the wait needs.
	issueLinkTypeGoneReads = 3
)

// testWaitIssueLinkTypeGone waits until Jira answers 404 for the link type
// issueLinkTypeGoneReads times in a row: right after a delete, Jira can still
// return the link type.
func testWaitIssueLinkTypeGone(client *atlassian.Client, id string) error {
	deadline := time.Now().Add(issueLinkTypeDisappearTimeout)
	gone := 0
	for {
		var result interface{}
		statusCode, err := client.GetWithStatus(context.Background(), "/rest/api/3/issueLinkType/"+atlassian.PathEscape(id), &result)
		if err != nil {
			return fmt.Errorf("reading issue link type %s: %w", id, err)
		}
		if statusCode == http.StatusNotFound {
			gone++
		} else {
			gone = 0
		}
		if gone == issueLinkTypeGoneReads {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %s, Jira had not answered 404 for issue link type %s %d times in a row (last status %d)",
				issueLinkTypeDisappearTimeout, id, issueLinkTypeGoneReads, statusCode)
		}
		time.Sleep(issueLinkTypeDisappearPoll)
	}
}
