package jira

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestStatusMappingsFor sends the configured mappings Jira asks for, lists
// the ones it asks for and the configuration lacks, and lists the configured
// ones it did not ask for, which are not sent.
func TestStatusMappingsFor(t *testing.T) {
	var required workflowSchemeRequiredMappings
	if err := json.Unmarshal([]byte(`{
  "statusMappingsByIssueTypes": [
    {"issueTypeId": "10001", "statusIds": ["3"]},
    {"issueTypeId": "10002", "statusIds": ["3", "10003"]}
  ],
  "statuses": [{"id": "3", "name": "In Progress"}, {"id": "10003", "name": "Review"}]
}`), &required); err != nil {
		t.Fatal(err)
	}
	configured := []workflowSchemeStatusMapping{
		{IssueTypeID: "10001", OldStatusID: "3", NewStatusID: "10000"},
		{IssueTypeID: "10002", OldStatusID: "3", NewStatusID: "10002"},
		{IssueTypeID: "10003", OldStatusID: "3", NewStatusID: "10000"},
		{IssueTypeID: "10001", OldStatusID: "10003", NewStatusID: "10000"},
	}

	overrides, missing, unused := statusMappingsFor(required, configured)
	wantOverrides := []workflowSchemeIssueTypeMappings{
		{IssueTypeID: "10001", StatusMappings: []workflowSchemeStatusMappingAPI{{OldStatusID: "3", NewStatusID: "10000"}}},
		{IssueTypeID: "10002", StatusMappings: []workflowSchemeStatusMappingAPI{{OldStatusID: "3", NewStatusID: "10002"}}},
	}
	if !reflect.DeepEqual(overrides, wantOverrides) {
		t.Errorf("overrides = %+v, want %+v", overrides, wantOverrides)
	}
	if want := []string{"issue type 10002, status 10003 (Review)"}; !reflect.DeepEqual(missing, want) {
		t.Errorf("missing = %q, want %q", missing, want)
	}
	if want := []string{"issue type 10001, status 10003", "issue type 10003, status 3"}; !reflect.DeepEqual(unused, want) {
		t.Errorf("unused = %q, want %q", unused, want)
	}
}
