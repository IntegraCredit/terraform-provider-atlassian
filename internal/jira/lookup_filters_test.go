package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// lookupServer answers every request with an empty last page and records the
// query of each request.
func lookupServer(t *testing.T) (*atlassian.Client, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var queries []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"values":[],"startAt":0,"maxResults":100,"total":0,"isLast":true}`))
	}))
	t.Cleanup(server.Close)

	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: server.URL, User: "test@test.com", Token: "test-token"})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client, func() []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return append([]url.Values(nil), queries...)
	}
}

// TestFindByIDFiltersByID reads a screen, a screen scheme, an issue type
// scheme and an issue type screen scheme through Jira's ID filter, in one
// request, rather than through every page of them. An ID that is not a
// number, which Jira's filter refuses, is not found without a request.
func TestFindByIDFiltersByID(t *testing.T) {
	ctx := context.Background()
	lookups := map[string]func(*atlassian.Client, string) (bool, error){
		"screen": func(c *atlassian.Client, id string) (bool, error) {
			screen, status, err := (&screenResource{client: c}).findScreenByID(ctx, id)
			return screen != nil || status != http.StatusNotFound, err
		},
		"screen scheme": func(c *atlassian.Client, id string) (bool, error) {
			_, found, err := (&screenSchemeResource{client: c}).findScreenSchemeByID(ctx, id)
			return found, err
		},
		"issue type scheme": func(c *atlassian.Client, id string) (bool, error) {
			_, found, err := (&issueTypeSchemeResource{client: c}).findSchemeByID(ctx, id)
			return found, err
		},
		"issue type screen scheme": func(c *atlassian.Client, id string) (bool, error) {
			_, found, err := (&issueTypeScreenSchemeResource{client: c}).findSchemeByID(ctx, id)
			return found, err
		},
	}

	for name, find := range lookups {
		t.Run(name, func(t *testing.T) {
			client, queries := lookupServer(t)
			found, err := find(client, "10404")
			if err != nil || found {
				t.Fatalf("find = %v, %v; want not found and no error", found, err)
			}
			got := queries()
			if len(got) != 1 || got[0].Get("id") != "10404" {
				t.Errorf("queries = %v, want one with id=10404", got)
			}
		})

		t.Run(name+" with an ID that is not a number", func(t *testing.T) {
			client, queries := lookupServer(t)
			found, err := find(client, "abc")
			if err != nil || found {
				t.Fatalf("find = %v, %v; want not found and no error", found, err)
			}
			if got := queries(); len(got) != 0 {
				t.Errorf("queries = %v, want none", got)
			}
		})
	}
}

// TestDataSourcesFilterByName looks a screen, a screen scheme, an issue type
// scheme and an issue type screen scheme up by name through Jira's
// queryString filter, rather than through every page of them.
func TestDataSourcesFilterByName(t *testing.T) {
	const name = "DEV: Kanban Epic Screen"
	dataSources := map[string]func(*atlassian.Client) datasource.DataSource{
		"screen":                   func(c *atlassian.Client) datasource.DataSource { return &screenDataSource{client: c} },
		"screen scheme":            func(c *atlassian.Client) datasource.DataSource { return &screenSchemeDataSource{client: c} },
		"issue type scheme":        func(c *atlassian.Client) datasource.DataSource { return &issueTypeSchemeDataSource{client: c} },
		"issue type screen scheme": func(c *atlassian.Client) datasource.DataSource { return &issueTypeScreenSchemeDataSource{client: c} },
	}

	for kind, newDataSource := range dataSources {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			client, queries := lookupServer(t)
			d := newDataSource(client)

			var schemaResp datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
			empty := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)
			configured := tfsdk.State{Schema: schemaResp.Schema, Raw: empty}
			if diags := configured.SetAttribute(ctx, path.Root("name"), name); diags.HasError() {
				t.Fatalf("building the configuration: %v", diags)
			}

			resp := datasource.ReadResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: empty}}
			d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: configured.Raw}}, &resp)

			if !resp.Diagnostics.HasError() || !strings.Contains(strings.ToLower(resp.Diagnostics[0].Summary()), "not found") {
				t.Errorf("diagnostics = %v, want not found", resp.Diagnostics)
			}
			got := queries()
			if len(got) != 1 || got[0].Get("queryString") != name {
				t.Errorf("queries = %v, want one with queryString=%q", got, name)
			}
		})
	}
}
