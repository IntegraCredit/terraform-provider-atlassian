package jira_test

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// fakeWorkflows are the workflows the update API fake knows, by name: their
// IDs and statuses. A name it does not know is not found.
var fakeWorkflows = map[string]struct {
	id       string
	statuses []string
}{
	"jira":         {"wf-jira", []string{"10000", "3", "10002"}},
	"Old Workflow": {"wf-old", []string{"10000", "3", "10002"}},
	"New Workflow": {"wf-new", []string{"10000", "10002"}},
	"Bug Workflow": {"wf-bug", []string{"10000", "3", "10002"}},
}

// fakeStatusNames are the names of the fake workflows' statuses.
var fakeStatusNames = map[string]string{"10000": "To Do", "3": "In Progress", "10002": "Done"}

// fakeProjectIssueTypes are the issue types of the project that uses the
// scheme once inUse is set.
var fakeProjectIssueTypes = []string{"10001", "10002"}

const fakeTaskID = "10010"

func fakeWorkflowName(id string) string {
	for name, wf := range fakeWorkflows {
		if wf.id == id {
			return name
		}
	}
	return ""
}

type fakeAssociation struct {
	IssueTypeIDs []string `json:"issueTypeIds"`
	WorkflowID   string   `json:"workflowId"`
}

type fakeUpdate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     struct {
		ID            string `json:"id"`
		VersionNumber int64  `json:"versionNumber"`
	} `json:"version"`
	DefaultWorkflowID                 string            `json:"defaultWorkflowId"`
	WorkflowsForIssueTypes            []fakeAssociation `json:"workflowsForIssueTypes"`
	StatusMappingsByIssueTypeOverride []struct {
		IssueTypeID    string `json:"issueTypeId"`
		StatusMappings []struct {
			OldStatusID string `json:"oldStatusId"`
			NewStatusID string `json:"newStatusId"`
		} `json:"statusMappings"`
	} `json:"statusMappingsByIssueTypeOverride"`
}

// requiredMappings returns, per issue type of the project, the statuses its
// current workflow has and the workflow in the change does not, and the same
// statuses per pair of old and new workflow names, as Jira lists them both.
// It needs none while no project uses the scheme. The caller holds the lock.
func (s *workflowSchemeMockState) requiredMappings(defaultWorkflowID string, associations []fakeAssociation) (
	map[string][]string, map[[2]string][]string) {
	required, byWorkflows := map[string][]string{}, map[[2]string][]string{}
	if !s.inUse {
		return required, byWorkflows
	}
	for _, issueType := range fakeProjectIssueTypes {
		oldName := s.defaultWorkflow
		if name, ok := s.issueTypeMappings[issueType]; ok {
			oldName = name
		}
		newName := fakeWorkflowName(defaultWorkflowID)
		if newName == "" {
			newName = "jira"
		}
		for _, a := range associations {
			if slices.Contains(a.IssueTypeIDs, issueType) {
				newName = fakeWorkflowName(a.WorkflowID)
			}
		}
		pair := [2]string{oldName, newName}
		for _, status := range fakeWorkflows[oldName].statuses {
			if !slices.Contains(fakeWorkflows[newName].statuses, status) {
				required[issueType] = append(required[issueType], status)
				if !slices.Contains(byWorkflows[pair], status) {
					byWorkflows[pair] = append(byWorkflows[pair], status)
				}
			}
		}
	}
	return required, byWorkflows
}

func (s *workflowSchemeMockState) readItem() map[string]interface{} {
	byWorkflow := map[string][]string{}
	for issueType, name := range s.issueTypeMappings {
		byWorkflow[name] = append(byWorkflow[name], issueType)
	}
	associations := []interface{}{}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range byWorkflow {
			if !yield(k) {
				return
			}
		}
	}) {
		issueTypes := byWorkflow[name]
		slices.Sort(issueTypes)
		associations = append(associations, map[string]interface{}{
			"issueTypeIds": issueTypes,
			"workflow":     map[string]string{"id": fakeWorkflows[name].id, "name": name},
		})
	}
	return map[string]interface{}{
		"id":          strconv.FormatInt(s.id, 10),
		"name":        s.name,
		"description": s.description,
		"scope":       map[string]string{"type": "GLOBAL"},
		"version":     map[string]interface{}{"id": fmt.Sprintf("version-%d", s.version), "versionNumber": s.version},
		"defaultWorkflow": map[string]string{
			"id": fakeWorkflows[s.defaultWorkflow].id, "name": s.defaultWorkflow,
		},
		"workflowsForIssueTypes": associations,
	}
}

// serveUpdateAPI answers Jira's workflow scheme update API as Jira Cloud
// does, and reports whether the request was one of its endpoints: the bulk
// scheme read, the workflow lookup by name, the required status mappings, the
// update and its task. An update that moves issues answers 303 with the task,
// unless noTaskBody is set, and a Location header, unless noTaskLocation is
// set. serverErrorAfterApply, conflict, readServerErrors and rateLimitTask
// make requests fail as described on the state.
func (s *workflowSchemeMockState) serveUpdateAPI(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.Method == http.MethodPost && s.readServerErrors[r.URL.Path] {
		delete(s.readServerErrors, r.URL.Path)
		http.Error(w, `{"errorMessages":["Bad gateway"]}`, http.StatusBadGateway)
		return true
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflowscheme/read":
		var body struct {
			WorkflowSchemeIDs []string `json:"workflowSchemeIds"`
		}
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck
		items := []interface{}{}
		if s.id != 0 && slices.Contains(body.WorkflowSchemeIDs, strconv.FormatInt(s.id, 10)) {
			items = append(items, s.readItem())
		}
		json.NewEncoder(w).Encode(items) //nolint:errcheck

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
		var body struct {
			WorkflowNames []string `json:"workflowNames"`
		}
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck
		found := []interface{}{}
		for _, name := range body.WorkflowNames {
			if wf, ok := fakeWorkflows[name]; ok {
				found = append(found, map[string]string{"id": wf.id, "name": name})
			}
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"workflows": found, "statuses": []interface{}{}}) //nolint:errcheck

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflowscheme/update/mappings":
		var body struct {
			DefaultWorkflowID      string            `json:"defaultWorkflowId"`
			WorkflowsForIssueTypes []fakeAssociation `json:"workflowsForIssueTypes"`
		}
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck
		byIssueType, byWorkflow := []interface{}{}, []interface{}{}
		statuses := []interface{}{}
		required, byWorkflows := s.requiredMappings(body.DefaultWorkflowID, body.WorkflowsForIssueTypes)
		for _, pair := range slices.SortedFunc(maps.Keys(byWorkflows), func(a, b [2]string) int {
			return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1])
		}) {
			byWorkflow = append(byWorkflow, map[string]interface{}{
				"sourceWorkflowId": fakeWorkflows[pair[0]].id, "targetWorkflowId": fakeWorkflows[pair[1]].id,
				"statusIds": byWorkflows[pair],
			})
		}
		for _, issueType := range fakeProjectIssueTypes {
			ids, ok := required[issueType]
			if !ok {
				continue
			}
			byIssueType = append(byIssueType, map[string]interface{}{"issueTypeId": issueType, "statusIds": ids})
			for _, id := range ids {
				statuses = append(statuses, map[string]string{"id": id, "name": fakeStatusNames[id], "category": "IN_PROGRESS"})
			}
		}
		json.NewEncoder(w).Encode(map[string]interface{}{ //nolint:errcheck
			"statusMappingsByIssueTypes": byIssueType, "statusMappingsByWorkflows": byWorkflow,
			"statuses": statuses, "statusesPerWorkflow": []interface{}{},
		})

	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflowscheme/update":
		raw, _ := io.ReadAll(r.Body)
		var body fakeUpdate
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return true
		}
		if s.conflict || body.Version.VersionNumber != s.version {
			http.Error(w, `{"errorMessages":["The workflow scheme has changed."]}`, http.StatusConflict)
			return true
		}
		moves := map[[2]string]string{}
		for _, o := range body.StatusMappingsByIssueTypeOverride {
			for _, m := range o.StatusMappings {
				moves[[2]string{o.IssueTypeID, m.OldStatusID}] = m.NewStatusID
			}
		}
		required, _ := s.requiredMappings(body.DefaultWorkflowID, body.WorkflowsForIssueTypes)
		for issueType, ids := range required {
			for _, id := range ids {
				if _, ok := moves[[2]string{issueType, id}]; !ok {
					http.Error(w, fmt.Sprintf(`{"errorMessages":["Status %s of issue type %s needs a mapping."]}`, id, issueType),
						http.StatusBadRequest)
					return true
				}
			}
		}
		s.updates = append(s.updates, raw)

		s.name, s.description = body.Name, body.Description
		s.defaultWorkflow = fakeWorkflowName(body.DefaultWorkflowID)
		if s.defaultWorkflow == "" {
			s.defaultWorkflow = "jira"
		}
		s.issueTypeMappings = map[string]string{}
		for _, a := range body.WorkflowsForIssueTypes {
			for _, issueType := range a.IssueTypeIDs {
				s.issueTypeMappings[issueType] = fakeWorkflowName(a.WorkflowID)
			}
		}
		s.version++
		for issueType, status := range s.issueStatus {
			if to, ok := moves[[2]string{issueType, status}]; ok {
				s.issueStatus[issueType] = to
			}
		}
		if s.serverErrorAfterApply {
			s.serverErrorAfterApply = false
			http.Error(w, `{"errorMessages":["Bad gateway"]}`, http.StatusBadGateway)
			return true
		}

		if len(moves) == 0 {
			w.Write([]byte(`{}`)) //nolint:errcheck
			return true
		}
		if !s.noTaskLocation {
			w.Header().Set("Location", "/rest/api/3/task/"+fakeTaskID)
		}
		w.WriteHeader(http.StatusSeeOther)
		if !s.noTaskBody {
			json.NewEncoder(w).Encode(map[string]string{"id": fakeTaskID, "status": "ENQUEUED"}) //nolint:errcheck
		}

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/task/"+fakeTaskID:
		if s.rateLimitTask {
			s.rateLimitTask = false
			w.Header().Set("Retry-After", "1")
			http.Error(w, `{"errorMessages":["Rate limit exceeded."]}`, http.StatusTooManyRequests)
			return true
		}
		s.taskPolls++
		json.NewEncoder(w).Encode(map[string]string{"id": fakeTaskID, "status": "COMPLETE"}) //nolint:errcheck

	default:
		return false
	}
	return true
}
