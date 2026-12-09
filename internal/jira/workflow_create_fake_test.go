package jira

import (
	"encoding/json"
	"fmt"
)

// ApplyWorkflowCreate returns the bulk read response Jira gives for a workflow
// it created from a bulk create request: the first workflow in create, with
// the given entity ID and version 0. Each status keeps its reference, layout
// and properties; each transition keeps its ID, a transition without
// conditions reads back with an empty condition group, and every rule gets a
// new ID. The response's statuses are the create request's. The mocks in this
// package and in jira_test use it as Jira's side of the create.
func ApplyWorkflowCreate(create []byte, id string) ([]byte, error) {
	var body map[string]interface{}
	if err := json.Unmarshal(create, &body); err != nil {
		return nil, fmt.Errorf("decoding create: %w", err)
	}
	created, _ := body["workflows"].([]interface{})
	if len(created) == 0 {
		return nil, fmt.Errorf("no workflow to create")
	}
	wf := created[0].(map[string]interface{})

	var statuses []interface{}
	for _, s := range wf["statuses"].([]interface{}) {
		sm := s.(map[string]interface{})
		statuses = append(statuses, map[string]interface{}{
			"statusReference": sm["statusReference"],
			"layout":          valueOrEmptyObject(sm["layout"]),
			"properties":      valueOrEmptyObject(sm["properties"]),
			"deprecated":      false,
		})
	}

	ids := 0
	newID := func() string {
		ids++
		return fmt.Sprintf("created-rule-%d", ids)
	}
	transitions, _ := wf["transitions"].([]interface{})
	for _, t := range transitions {
		tm := t.(map[string]interface{})
		for _, key := range []string{"validators", "actions", "triggers"} {
			assignRuleIDs(tm[key], newID)
		}
		if c, ok := tm["conditions"].(map[string]interface{}); ok {
			assignConditionIDs(c, newID)
		} else {
			tm["conditions"] = map[string]interface{}{
				"operation": "ALL", "conditions": []interface{}{}, "conditionGroups": []interface{}{},
			}
		}
		if _, ok := tm["description"]; !ok {
			tm["description"] = ""
		}
	}

	var defs []interface{}
	for _, s := range body["statuses"].([]interface{}) {
		sm := s.(map[string]interface{})
		defs = append(defs, map[string]interface{}{
			"id": sm["id"], "statusReference": sm["statusReference"], "name": sm["name"],
			"statusCategory": sm["statusCategory"], "description": sm["description"],
			"scope": map[string]interface{}{"type": "GLOBAL"},
		})
	}

	description, _ := wf["description"].(string)
	return json.Marshal(map[string]interface{}{
		"statuses": defs,
		"workflows": []interface{}{map[string]interface{}{
			"id":               id,
			"name":             wf["name"],
			"description":      description,
			"version":          map[string]interface{}{"id": "00000000-0000-0000-0000-000000000000", "versionNumber": 0},
			"scope":            map[string]interface{}{"type": "GLOBAL"},
			"isEditable":       true,
			"startPointLayout": valueOrEmptyObject(wf["startPointLayout"]),
			"statuses":         statuses,
			"transitions":      transitions,
		}},
	})
}
