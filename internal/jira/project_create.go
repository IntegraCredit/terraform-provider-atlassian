package jira

import (
	"context"
	"encoding/json"
	"errors"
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
// projectCreateFailedMessage. createProject then sends the create again, up to
// projectCreateRetries times. The failed task can leave a half-made project,
// which holds the key: createProject deletes it first when
// deleteLeftProject's checks pass, and fails when they do not.
func createProject(ctx context.Context, client *atlassian.Client, body jiraProjectWriteRequest) (jiraProjectAPIResponse, error) {
	keyPath := "/rest/api/3/project/" + atlassian.PathEscape(body.Key)

	// A project that has the key before the create is not this create's, so it
	// is never deleted. That includes a key whose lookup fails.
	var before jiraProjectAPIResponse
	beforeStatus, beforeErr := client.GetWithStatus(ctx, keyPath, &before)
	keyWasFree := beforeErr == nil && beforeStatus == http.StatusNotFound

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

		var left jiraProjectAPIResponse
		lookup, lookupErr := client.GetWithStatus(ctx, keyPath, &left)
		if lookupErr != nil {
			return result, fmt.Errorf("%w; looking up project %s after that: %v", err, body.Key, lookupErr)
		}
		if lookup != http.StatusNotFound {
			var kept error
			switch {
			case !keyWasFree:
				kept = errors.New("the key was not known to be free before the create")
			case attempt > projectCreateRetries:
				kept = fmt.Errorf("the create was sent %d times", attempt)
			default:
				kept = deleteLeftProject(ctx, client, body, left)
			}
			if kept != nil {
				return result, fmt.Errorf("%w; Jira now has a project with key %s (ID %s), which the failed create may "+
					"have left half made. The provider did not replace it: %w. Check it in Jira, then import it or delete it",
					err, body.Key, left.ID, kept)
			}
		} else if attempt > projectCreateRetries {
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

// deleteLeftProject deletes left, the project that a failed create of body
// left. It deletes it for good, since a project in Jira's trash keeps its key.
// That cannot be undone, so it returns an error, and deletes nothing, unless
// left is what body asked for and Jira says it has no issues.
func deleteLeftProject(ctx context.Context, client *atlassian.Client, body jiraProjectWriteRequest, left jiraProjectAPIResponse) error {
	if left.ID == "" || left.Key != body.Key || left.Name != body.Name ||
		left.ProjectTypeKey != body.ProjectTypeKey || left.Lead.AccountID != body.LeadAccountID {
		return errors.New("its key, name, type or lead differs from the configuration")
	}

	// Only the project search returns the issue count.
	id := left.ID.String()
	var search struct {
		Values []struct {
			ID      json.Number `json:"id"`
			Insight struct {
				TotalIssueCount *int64 `json:"totalIssueCount"`
			} `json:"insight"`
		} `json:"values"`
	}
	status, err := client.GetWithStatus(ctx, "/rest/api/3/project/search?expand=insight&id="+atlassian.QueryEscape(id), &search)
	switch {
	case err != nil:
		return fmt.Errorf("counting its issues: %w", err)
	case status == http.StatusNotFound || len(search.Values) != 1 || search.Values[0].ID != left.ID ||
		search.Values[0].Insight.TotalIssueCount == nil:
		return errors.New("the project search did not return its issue count")
	case *search.Values[0].Insight.TotalIssueCount != 0:
		return fmt.Errorf("it has %d issues", *search.Values[0].Insight.TotalIssueCount)
	}

	// By ID, so that only the project checked above can be deleted.
	if _, err := client.DeleteWithStatus(ctx, "/rest/api/3/project/"+atlassian.PathEscape(id)+"?enableUndo=false"); err != nil {
		return fmt.Errorf("deleting it: %w", err)
	}
	return nil
}
