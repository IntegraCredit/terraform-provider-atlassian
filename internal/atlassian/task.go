package atlassian

import (
	"context"
	"fmt"
	"time"
)

// taskPollInterval and taskTimeout bound WaitForTask. Tests shorten the interval.
var (
	taskPollInterval = 2 * time.Second
	taskTimeout      = 10 * time.Minute
)

// taskResponse is the part of GET /rest/api/3/task/{taskId} that WaitForTask reads.
type taskResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// WaitForTask polls a Jira asynchronous task until it ends. It returns nil
// when the task completes, and an error when it fails, is cancelled or does
// not end within taskTimeout.
func (c *Client) WaitForTask(ctx context.Context, taskID string) error {
	task, err := c.waitForTaskEnd(ctx, taskID)
	if err != nil {
		return err
	}
	if task.Status != "COMPLETE" {
		return fmt.Errorf("task %s ended with status %s: %s", taskID, task.Status, task.Message)
	}
	return nil
}

// waitForTaskEnd polls a Jira asynchronous task until it ends, and returns it
// however it ended: COMPLETE, FAILED, CANCEL_REQUESTED, CANCELLED or DEAD. It
// returns an error when the task cannot be read or does not end within
// taskTimeout.
func (c *Client) waitForTaskEnd(ctx context.Context, taskID string) (taskResponse, error) {
	taskPath := "/rest/api/3/task/" + PathEscape(taskID)
	ctx, cancel := context.WithTimeout(ctx, taskTimeout)
	defer cancel()
	for {
		var task taskResponse
		if err := c.Get(ctx, taskPath, &task); err != nil {
			return task, fmt.Errorf("polling task %s: %w", taskID, err)
		}
		if err := ctx.Err(); err != nil {
			return task, fmt.Errorf("polling task %s: %w", taskID, err)
		}

		if task.Status != "ENQUEUED" && task.Status != "RUNNING" {
			return task, nil
		}

		select {
		case <-ctx.Done():
			return taskResponse{}, ctx.Err()
		case <-time.After(taskPollInterval):
		}
	}
}
