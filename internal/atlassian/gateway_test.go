package atlassian

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const testCloudID = "68dae7a4-2e9b-45ca-905b-c7274afe952c"

// newGatewayTestClient returns a client whose site and API gateway are two
// test servers. tenantInfo is the site's GET /_edge/tenant_info body.
func newGatewayTestClient(t *testing.T, tenantInfo string, tenantReads *atomic.Int32, gateway http.HandlerFunc) *Client {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/_edge/tenant_info" {
			t.Errorf("site got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		tenantReads.Add(1)
		_, _ = w.Write([]byte(tenantInfo))
	}))
	t.Cleanup(site.Close)
	gw := httptest.NewServer(gateway)
	t.Cleanup(gw.Close)

	client, err := NewClient(ClientConfig{URL: site.URL, User: "u@example.com", Token: "t", APIGatewayURL: gw.URL + "/", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestAutomationClient(t *testing.T) {
	var tenantReads atomic.Int32
	var gotPaths []string
	var contentTypes []string
	client := newGatewayTestClient(t, `{"cloudId":"`+testCloudID+`"}`, &tenantReads, func(w http.ResponseWriter, r *http.Request) {
		if user, token, ok := r.BasicAuth(); !ok || user != "u@example.com" || token != "t" {
			t.Errorf("gateway request without the site's credentials")
		}
		gotPaths = append(gotPaths, r.Method+" "+r.URL.Path)
		contentTypes = append(contentTypes, r.Header.Get("Content-Type"))
		_, _ = w.Write([]byte(`{}`))
	})
	ctx := context.Background()

	cloudID, err := client.CloudID(ctx)
	if err != nil || cloudID != testCloudID {
		t.Fatalf("CloudID = %q, %v", cloudID, err)
	}
	automation, err := client.Automation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	again, err := client.Automation(ctx)
	if err != nil || again != automation {
		t.Errorf("second Automation call returned another client: %v", err)
	}
	if got := tenantReads.Load(); got != 1 {
		t.Errorf("tenant_info read %d times, want once", got)
	}

	var out map[string]any
	if err := automation.Get(ctx, "/rule/abc", &out); err != nil {
		t.Fatal(err)
	}
	if _, err := automation.DeleteWithStatus(ctx, "/rule/abc"); err != nil {
		t.Fatal(err)
	}

	base := "/automation/public/jira/" + testCloudID + "/rest/v1"
	wantPaths := []string{"GET " + base + "/rule/abc", "DELETE " + base + "/rule/abc"}
	if len(gotPaths) != 2 || gotPaths[0] != wantPaths[0] || gotPaths[1] != wantPaths[1] {
		t.Errorf("gateway paths = %q, want %q", gotPaths, wantPaths)
	}
	// The automation API answers a DELETE without Content-Type with 415.
	if contentTypes[1] != "application/json" {
		t.Errorf("DELETE Content-Type = %q, want application/json", contentTypes[1])
	}
}

func TestCloudIDErrors(t *testing.T) {
	var tenantReads atomic.Int32
	client := newGatewayTestClient(t, `{}`, &tenantReads, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("gateway got %s %s", r.Method, r.URL.Path)
	})
	ctx := context.Background()

	if _, err := client.Automation(ctx); err == nil {
		t.Fatal("Automation succeeded without a cloud ID")
	}
	// A failed read is not kept: the next call reads again.
	if _, err := client.CloudID(ctx); err == nil {
		t.Fatal("CloudID succeeded without a cloud ID")
	}
	if got := tenantReads.Load(); got != 2 {
		t.Errorf("tenant_info read %d times, want 2", got)
	}
}

func TestAPIGatewayURL(t *testing.T) {
	t.Setenv("ATLASSIAN_API_GATEWAY_URL", "")
	client, err := NewClient(ClientConfig{URL: "https://site.example", User: "u", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if client.gatewayURL != DefaultAPIGatewayURL {
		t.Errorf("default gateway = %q, want %q", client.gatewayURL, DefaultAPIGatewayURL)
	}

	t.Setenv("ATLASSIAN_API_GATEWAY_URL", "https://env.example/")
	client, _ = NewClient(ClientConfig{URL: "https://site.example", User: "u", Token: "t"})
	if client.gatewayURL != "https://env.example" {
		t.Errorf("env gateway = %q", client.gatewayURL)
	}

	client, _ = NewClient(ClientConfig{URL: "https://site.example", User: "u", Token: "t", APIGatewayURL: "https://explicit.example"})
	if client.gatewayURL != "https://explicit.example" {
		t.Errorf("explicit gateway = %q", client.gatewayURL)
	}
}

// A site client sends Content-Type only with a body, as before.
func TestSiteClientContentType(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client, _ := NewClient(ClientConfig{URL: server.URL, User: "u", Token: "t"})
	if _, err := client.DeleteWithStatus(context.Background(), "/x"); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("site DELETE Content-Type = %q, want none", got)
	}
}
