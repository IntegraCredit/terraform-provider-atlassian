package jira

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// projectCreateFailedMessage is part of Jira's 500 for a project create
// whose background task failed: "Failed to create Project from async task:
// <task ID>, cause: FAILED".
const projectCreateFailedMessage = "Failed to create Project from async task"

// projectCreateRetries is how many times createProject sends the create again
// after such a 500, and projectCreateRetryDelay how long it waits before the
// first retry; each wait after that is twice as long. Tests shorten the delay.
var (
	projectCreateRetries    = 3
	projectCreateRetryDelay = 5 * time.Second
)

// createProject creates a project. Jira creates a project in a background
// task, and when that task fails it answers 500 with
// projectCreateFailedMessage. createProject then looks the key up. When Jira
// has no project with the key, it sends the create again, up to
// projectCreateRetries times. When Jira has one, it fails, since the failed
// task may have left that project half made.
func createProject(ctx context.Context, client *atlassian.Client, body jiraProjectWriteRequest) (jiraProjectAPIResponse, error) {
	delay := projectCreateRetryDelay
	for attempt := 1; ; attempt++ {
		var result jiraProjectAPIResponse
		status, err := client.PostWithStatus(ctx, "/rest/api/3/project", body, &result)
		// PostWithStatus answers a 404 with no error, but a create has nothing
		// to be absent.
		if status == http.StatusNotFound {
			return result, fmt.Errorf("POST /rest/api/3/project: unexpected status %d", status)
		}
		if err == nil {
			return result, nil
		}
		if status != http.StatusInternalServerError || !strings.Contains(err.Error(), projectCreateFailedMessage) {
			return result, err
		}

		var existing jiraProjectAPIResponse
		lookup, lookupErr := client.GetWithStatus(ctx, "/rest/api/3/project/"+atlassian.PathEscape(body.Key), &existing)
		switch {
		case lookupErr != nil:
			return result, fmt.Errorf("%w; looking up project %s after that: %v", err, body.Key, lookupErr)
		case lookup != http.StatusNotFound:
			return result, fmt.Errorf("%w; Jira now has a project with key %s (ID %s), which the failed create may "+
				"have left half made: check it in Jira, then import it or delete it", err, body.Key, existing.ID)
		case attempt > projectCreateRetries:
			return result, fmt.Errorf("%w (sent the create %d times)", err, attempt)
		}

		select {
		case <-ctx.Done():
			return result, fmt.Errorf("%w; waiting to send the create again: %v", err, ctx.Err())
		case <-time.After(delay):
		}
		delay *= 2
	}
}
