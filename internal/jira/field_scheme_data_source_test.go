package jira_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/jira"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/testutil"
)

func TestAccFieldSchemeDataSource(t *testing.T) {
	fake := useFakeFieldSchemes(t)
	id := fake.CreateScheme("Looked up")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
data "atlassian_jira_field_scheme" "t" {
  name = "Looked up"
}

data "atlassian_jira_field_scheme" "default" {
  name = "Default Field Scheme"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.t", "id", id),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.t", "is_default", "false"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.t", "fields.summary.required", "true"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.t", "fields.environment.renderer_type", jira.FakeWikiRenderer),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.t", "fields.customfield_10011.available_on.0", "10000"),
					resource.TestCheckNoResourceAttr("data.atlassian_jira_field_scheme.t", "fields.dataclassification.required"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.default", "id", "1"),
					resource.TestCheckResourceAttr("data.atlassian_jira_field_scheme.default", "is_default", "true"),
				),
			},
			{
				// The search matches substrings; only the exact name counts.
				Config: `
data "atlassian_jira_field_scheme" "t" {
  name = "Looked"
}
`,
				ExpectError: regexp.MustCompile(`No field scheme found with name "Looked"`),
			},
		},
	})
}

// A scheme deleted between the search and the read of its fields is not found.
func TestAccFieldSchemeDataSource_deletedDuringRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/3/config/fieldschemes" {
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":100,"total":1,"isLast":true,` +
				`"values":[{"id":101,"name":"Gone","isDefault":false}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorMessages":["The field scheme was not found."]}`))
	}))
	t.Cleanup(srv.Close)
	setMockAtlassianEnv(t, srv.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testutil.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
data "atlassian_jira_field_scheme" "t" {
  name = "Gone"
}
`,
				ExpectError: regexp.MustCompile(`No field scheme found with name "Gone"`),
			},
		},
	})
}
