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
					_, err = client.DeleteWithStatus(context.Background(),
						"/rest/api/3/issueLinkType/"+atlassian.PathEscape(s.RootModule().Resources[issueLinkTypeAddress].Primary.ID))
					return err
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// testCheckIssueLinkTypeDestroyed checks that Jira no longer has the link
// types. A deleted link type can still be returned by GET for a moment, so it
// waits for the 404.
func testCheckIssueLinkTypeDestroyed(s *terraform.State) error {
	client, err := testutil.SweepClient()
	if err != nil {
		return fmt.Errorf("creating client for destroy check: %w", err)
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "atlassian_jira_issue_link_type" {
			continue
		}
		deadline := time.Now().Add(issueLinkTypeDisappearTimeout)
		for {
			var result interface{}
			statusCode, err := client.GetWithStatus(context.Background(), "/rest/api/3/issueLinkType/"+atlassian.PathEscape(rs.Primary.ID), &result)
			if err != nil {
				return fmt.Errorf("error checking issue link type %s destruction: %w", rs.Primary.ID, err)
			}
			if statusCode == http.StatusNotFound {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("issue link type %s still exists %s after the destroy (status %d)",
					rs.Primary.ID, issueLinkTypeDisappearTimeout, statusCode)
			}
			time.Sleep(issueLinkTypeDisappearPoll)
		}
	}
	return nil
}

const (
	issueLinkTypeDisappearTimeout = time.Minute
	issueLinkTypeDisappearPoll    = 2 * time.Second
)
