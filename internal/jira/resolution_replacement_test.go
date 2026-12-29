package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestResolutionReplacementFor uses the configured replacement, or else
// Jira's default resolution, and refuses a resolution that would replace
// itself or a delete with no replacement.
func TestResolutionReplacementFor(t *testing.T) {
	cases := []struct {
		name       string
		configured types.String
		search     string
		want       string
		wantErr    string
	}{
		{name: "configured", configured: types.StringValue("10001"), want: "10001"},
		{name: "configured itself", configured: types.StringValue("10100"), wantErr: "names resolution 10100 itself"},
		{name: "default", configured: types.StringNull(),
			search: `{"isLast":true,"values":[{"id":"10000","name":"Done","default":true}]}`, want: "10000"},
		{name: "default is itself", configured: types.StringNull(),
			search:  `{"isLast":true,"values":[{"id":"10100","name":"Old","default":true}]}`,
			wantErr: "is Jira's default resolution"},
		{name: "no default", configured: types.StringNull(), search: `{"isLast":true,"values":[]}`,
			wantErr: "Jira has no default resolution"},
		{name: "default filter ignored", configured: types.StringNull(),
			search: `{"isLast":true,"values":[{"id":"10002","name":"Won't Do"},{"id":"10000","name":"Done","default":true}]}`,
			want:   "10000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/rest/api/3/resolution/search" ||
					r.URL.Query().Get("onlyDefault") != "true" || tc.search == "" {
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(tc.search))
			}))
			defer server.Close()

			r := &resolutionResource{client: newTestClient(t, server)}
			got, err := r.replacementFor(context.Background(), "10100", tc.configured)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %s", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("error = %v, want one with %q", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("replacement = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestResolutionResourceDelete_NoReplacement deletes nothing and succeeds when
// Jira has no resolution to give the issues and the resolution is already
// gone, and fails when it is still there.
func TestResolutionResourceDelete_NoReplacement(t *testing.T) {
	for _, exists := range []bool{false, true} {
		name := "already gone"
		if exists {
			name = "still there"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/resolution/search":
					_, _ = w.Write([]byte(`{"isLast":true,"values":[]}`))
				case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/resolution/10100" && exists:
					_, _ = w.Write([]byte(`{"id":"10100","name":"Duplicate"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/resolution/10100":
					w.WriteHeader(http.StatusNotFound)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()

			ctx := context.Background()
			r := &resolutionResource{client: newTestClient(t, server)}
			var schemaResp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
			state := tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)}
			if diags := state.Set(ctx, &resolutionResourceModel{
				ID: types.StringValue("10100"), Name: types.StringValue("Duplicate"),
				Description: types.StringValue(""), ReplaceWithID: types.StringNull(),
			}); diags.HasError() {
				t.Fatalf("setting state: %v", diags)
			}

			resp := resource.DeleteResponse{State: state}
			r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
			errs := resp.Diagnostics.Errors()
			switch {
			case !exists && len(errs) != 0:
				t.Errorf("errors = %v, want none", errs)
			case exists && (len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Jira has no default resolution")):
				t.Errorf("errors = %v, want one saying Jira has no default resolution", errs)
			}
		})
	}
}
