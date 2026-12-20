package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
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
