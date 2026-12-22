package atlassian

import (
	"context"
	"fmt"
	"sync"
)

// gatewayState holds what a client learns about its site for the APIs that
// Atlassian's API gateway serves: the site's cloud ID, and the client for the
// automation rule API. The site's client looks them up once and keeps them.
type gatewayState struct {
	mu         sync.Mutex
	cloudID    string
	automation *Client
}

// tenantInfo is the response of a site's GET /_edge/tenant_info.
type tenantInfo struct {
	CloudID string `json:"cloudId"`
}

// CloudID returns the cloud ID of the site. The API gateway's paths and
// Atlassian resource identifiers (ARIs) name a site by its cloud ID. The
// client reads it from the site's GET /_edge/tenant_info the first time and
// keeps it.
func (c *Client) CloudID(ctx context.Context) (string, error) {
	c.gateway.mu.Lock()
	defer c.gateway.mu.Unlock()
	return c.cloudIDLocked(ctx)
}

// cloudIDLocked is CloudID for a caller that holds c.gateway.mu.
func (c *Client) cloudIDLocked(ctx context.Context) (string, error) {
	if c.gateway.cloudID != "" {
		return c.gateway.cloudID, nil
	}

	var info tenantInfo
	if err := c.Get(ctx, "/_edge/tenant_info", &info); err != nil {
		return "", fmt.Errorf("reading the site's cloud ID: %w", err)
	}
	if info.CloudID == "" {
		return "", fmt.Errorf("reading the site's cloud ID: GET /_edge/tenant_info returned no cloudId")
	}

	c.gateway.cloudID = info.CloudID
	return info.CloudID, nil
}

// Automation returns a client for the site's Jira automation REST API, which
// the API gateway serves at
// {gateway}/automation/public/jira/{cloudId}/rest/v1. Its paths are relative
// to that base, for example "/rule/{ruleUuid}", and never reach the site.
// It authenticates and retries like the site's client, and sends
// Content-Type: application/json on every request, because the API answers a
// DELETE without it with 415. The first call reads the site's cloud ID.
func (c *Client) Automation(ctx context.Context) (*Client, error) {
	c.gateway.mu.Lock()
	defer c.gateway.mu.Unlock()

	if c.gateway.automation != nil {
		return c.gateway.automation, nil
	}

	cloudID, err := c.cloudIDLocked(ctx)
	if err != nil {
		return nil, err
	}

	c.gateway.automation = &Client{
		baseURL:    fmt.Sprintf("%s/automation/public/jira/%s/rest/v1", c.gatewayURL, PathEscape(cloudID)),
		user:       c.user,
		token:      c.token,
		version:    c.version,
		httpClient: c.httpClient,
		gatewayURL: c.gatewayURL,
		gateway:    c.gateway,
		alwaysJSON: true,
	}
	return c.gateway.automation, nil
}
