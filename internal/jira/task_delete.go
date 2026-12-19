package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// taskReference is the part of a Jira task that deleteWithTask reads.
type taskReference struct {
	ID string `json:"id"`
}

// deleteWithTask sends a DELETE that Jira runs as a task, such as the delete
// of a priority or a resolution, and waits for the task to end. Jira answers
// with 303: the task in the body and the task's URL in the Location header.
// It returns Jira's status, so the caller can treat 404 as already deleted.
// what names the request in errors, such as "the delete".
func deleteWithTask(ctx context.Context, client *atlassian.Client, apiPath, what string) (int, error) {
	// The client does not follow Jira's redirect to the task. If it did, and
	// the task read were rate limited, it would send the delete again.
	// WaitForTask reads the task instead.
	resp, err := client.Do(ctx, http.MethodDelete, apiPath, nil, atlassian.NoRedirect())
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("reading Jira's answer: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return http.StatusNotFound, nil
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
