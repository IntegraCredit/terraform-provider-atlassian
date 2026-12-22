package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// taskReference is the part of a Jira task that doTaskRequest reads.
type taskReference struct {
	ID string `json:"id"`
}

// sendTaskRequest posts body to apiPath and waits for the task Jira starts, if
// it starts one, such as the task that moves issues to their new statuses
// after a workflow scheme update. what names the request in errors, such as
// "the update".
func sendTaskRequest(ctx context.Context, client *atlassian.Client, apiPath string, body interface{}, what string) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}
	_, err = doTaskRequest(ctx, client, http.MethodPost, apiPath, payload, what)
	return err
}

// deleteWithTask sends a DELETE that Jira runs as a task, such as the delete
// of a priority or a resolution, and waits for the task to end. It returns
// Jira's status, and no error for a 404, so the caller can treat 404 as
// already deleted.
func deleteWithTask(ctx context.Context, client *atlassian.Client, apiPath, what string) (int, error) {
	status, err := doTaskRequest(ctx, client, http.MethodDelete, apiPath, nil, what)
	if status == http.StatusNotFound {
		return status, nil
	}
	return status, err
}

// doTaskRequest sends a request that Jira may run as a task and waits for the
// task to end. Jira answers with 303 then: the task in the body and the task's
// URL in the Location header. It returns Jira's status. what names the request
// in errors.
func doTaskRequest(ctx context.Context, client *atlassian.Client, method, apiPath string, payload []byte, what string) (int, error) {
	// The client does not follow Jira's redirect to the task. If it did, and
	// the task read were rate limited, it would send the request again.
	// WaitForTask reads the task instead.
	resp, err := client.Do(ctx, method, apiPath, payload, atlassian.NoRedirect())
	// The client does not retry a POST after a server error, and retries
	// other requests only a few times, so Jira may have applied the request
	// before it failed. After its last retry the client returns a
	// *atlassian.ServerError instead of the response.
	var serverErr *atlassian.ServerError
	if errors.As(err, &serverErr) {
		return serverErr.StatusCode, taskServerError(what, serverErr.StatusCode, serverErr.Body)
	}
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("reading Jira's answer: %w", err)
	}
	if resp.StatusCode >= 500 {
		return resp.StatusCode, taskServerError(what, resp.StatusCode, string(raw))
	}
	if resp.StatusCode != http.StatusSeeOther && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return resp.StatusCode, fmt.Errorf("%s was refused (HTTP %d): %s", what, resp.StatusCode, raw)
	}

	var task taskReference
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &task); err != nil {
			return resp.StatusCode, fmt.Errorf("decoding Jira's answer %q: %w", string(raw), err)
		}
	}
	if task.ID == "" && resp.StatusCode == http.StatusSeeOther {
		task.ID = taskIDFromLocation(resp.Header.Get("Location"))
	}
	if task.ID == "" {
		if resp.StatusCode == http.StatusSeeOther {
			return resp.StatusCode, fmt.Errorf("%s started a task that Jira did not name", what)
		}
		return resp.StatusCode, nil
	}
	if err := client.WaitForTask(ctx, task.ID); err != nil {
		return resp.StatusCode, fmt.Errorf("waiting for %s: %w", what, err)
	}
	return resp.StatusCode, nil
}

// taskServerError is the error for a task request that got a server error:
// Jira may have applied it.
func taskServerError(what string, status int, body string) error {
	return fmt.Errorf("%s got a server error (HTTP %d) and may have applied in Jira; "+
		"plan again to see what Jira holds: %s", what, status, body)
}

// taskIDFromLocation returns the task ID at the end of a task URL, such as
// https://example.atlassian.net/rest/api/3/task/10010. It returns "" when the
// URL names no task.
func taskIDFromLocation(location string) string {
	u, err := url.Parse(location)
	if err != nil {
		return ""
	}
	dir, id := path.Split(u.Path)
	if !strings.HasSuffix(dir, "/task/") {
		return ""
	}
	return id
}
