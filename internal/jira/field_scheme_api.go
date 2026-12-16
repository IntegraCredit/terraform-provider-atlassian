package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// Field schemes are Jira Cloud's replacement for field configurations and field
// configuration schemes. The REST group is marked experimental.

const (
	fieldSchemesPath          = "/rest/api/3/config/fieldschemes"
	fieldSchemeFieldsPath     = "/rest/api/3/config/fieldschemes/fields"
	fieldSchemeParametersPath = "/rest/api/3/config/fieldschemes/fields/parameters"
	fieldSchemeProjectsPath   = "/rest/api/3/config/fieldschemes/projects"

	// fieldSchemeBatchSize is Jira's limit on the fields one association or
	// parameter request names, and on the parameters one removal request names.
	fieldSchemeBatchSize = 100

	// The parameter names Jira uses in removal requests.
	fieldParamRequired = "isRequired"
	fieldParamDesc     = "description"
	fieldParamRenderer = "rendererType"

	// fieldOpRemove is the allowed operation of a field that may be removed from a
	// scheme or limited to some work types.
	fieldOpRemove = "REMOVE"
)

func fieldSchemePath(id string) string {
	return fieldSchemesPath + "/" + atlassian.PathEscape(id)
}

// fieldSchemeAPIScheme is a field scheme as Jira returns it. GET by ID returns the
// ID as a string and the list returns a number, so the ID is a json.Number.
type fieldSchemeAPIScheme struct {
	ID          json.Number `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	IsDefault   bool        `json:"isDefault"`
}

// fieldSchemeWriteRequest is the body of POST /config/fieldschemes and of
// PUT /config/fieldschemes/{id}.
type fieldSchemeWriteRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// fieldSchemeAPIParams are a field's settings in a scheme. In a request, an
// attribute left nil is not changed.
type fieldSchemeAPIParams struct {
	IsRequired   *bool   `json:"isRequired,omitempty"`
	Description  *string `json:"description,omitempty"`
	RendererType *string `json:"rendererType,omitempty"`
}

// fieldSchemeAPIWorkTypeParams are a field's settings for one work type. The
// search returns the work type ID as a string; requests send a number.
type fieldSchemeAPIWorkTypeParams struct {
	WorkTypeID json.Number `json:"workTypeId"`
	fieldSchemeAPIParams
}

// fieldSchemeAPIField is one field of a scheme as GET /config/fieldschemes/{id}/fields
// returns it. A field limited to some work types has no parameters, and one
// workTypeParameters entry for each of those work types. Any other field has
// parameters, and workTypeParameters only for work types that set something
// differently.
type fieldSchemeAPIField struct {
	FieldID               string                         `json:"fieldId"`
	AllowedOperations     []string                       `json:"allowedOperations"`
	Parameters            *fieldSchemeAPIParams          `json:"parameters"`
	RestrictedToWorkTypes []json.Number                  `json:"restrictedToWorkTypes"`
	WorkTypeParameters    []fieldSchemeAPIWorkTypeParams `json:"workTypeParameters"`
}

// fieldValues are the settings a field has on a work type, or on every work type
// that sets nothing of its own.
type fieldValues struct {
	Required     bool
	Description  string
	RendererType string
}

// fieldOverride holds what one work type sets differently. A nil attribute means
// the work type uses the field's own setting.
type fieldOverride struct {
	Required     *bool
	Description  *string
	RendererType *string
}

func (o fieldOverride) empty() bool {
	return o.Required == nil && o.Description == nil && o.RendererType == nil
}

// apply returns v with the override's attributes in place of v's.
func (o fieldOverride) apply(v fieldValues) fieldValues {
	if o.Required != nil {
		v.Required = *o.Required
	}
	if o.Description != nil {
		v.Description = *o.Description
	}
	if o.RendererType != nil {
		v.RendererType = *o.RendererType
	}
	return v
}

// schemeField is a field of a scheme in the resource's form: settings for every
// work type, and the work types that set something differently.
type schemeField struct {
	// AvailableOn is sorted. Nil means every work type.
	AvailableOn []string
	Values      fieldValues
	// RendererUnknown is set for a plan that leaves the renderer type to Jira.
	RendererUnknown bool
	Overrides       map[string]fieldOverride
}

// effective returns the settings the field has on a work type. An empty work type
// gives the settings of a work type that sets nothing of its own.
func (f schemeField) effective(workType string) fieldValues {
	if o, ok := f.Overrides[workType]; ok && workType != "" {
		return o.apply(f.Values)
	}
	return f.Values
}

// rendererUnknownOn reports whether the plan leaves the renderer type on a work
// type to Jira.
func (f schemeField) rendererUnknownOn(workType string) bool {
	if !f.RendererUnknown {
		return false
	}
	o, ok := f.Overrides[workType]
	return workType == "" || !ok || o.RendererType == nil
}

// jiraSchemeField is a field of a scheme as Jira stores it.
type jiraSchemeField struct {
	ID string
	// Locked is set when Jira does not let the field be removed from the scheme or
	// limited to some work types.
	Locked bool
	// Hidden is set when Jira allows no operation on the field at all.
	Hidden bool
	// AvailableOn is sorted. Nil means every work type.
	AvailableOn []string
	// Defaults are the settings of a field available on every work type.
	Defaults fieldValues
	// WorkTypes are Jira's workTypeParameters as stored: complete settings for
	// each work type of a limited field, otherwise only what a work type sets
	// differently.
	WorkTypes map[string]fieldOverride
}

// effective returns the settings the field has on a work type. An empty work type
// gives the settings of a work type that sets nothing of its own.
func (j jiraSchemeField) effective(workType string) fieldValues {
	if j.AvailableOn != nil {
		return j.WorkTypes[workType].apply(fieldValues{})
	}
	if workType == "" {
		return j.Defaults
	}
	return j.WorkTypes[workType].apply(j.Defaults)
}

// toJiraSchemeField converts a field from Jira's search response.
func toJiraSchemeField(api fieldSchemeAPIField) jiraSchemeField {
	j := jiraSchemeField{
		ID:     api.FieldID,
		Locked: !slices.Contains(api.AllowedOperations, fieldOpRemove),
		Hidden: len(api.AllowedOperations) == 0,
	}
	if len(api.RestrictedToWorkTypes) > 0 {
		for _, id := range api.RestrictedToWorkTypes {
			j.AvailableOn = append(j.AvailableOn, id.String())
		}
		sortWorkTypes(j.AvailableOn)
	}
	if api.Parameters != nil {
		j.Defaults = fieldOverride{
			Required:     api.Parameters.IsRequired,
			Description:  api.Parameters.Description,
			RendererType: api.Parameters.RendererType,
		}.apply(fieldValues{})
	}
	for _, wt := range api.WorkTypeParameters {
		if j.WorkTypes == nil {
			j.WorkTypes = map[string]fieldOverride{}
		}
		j.WorkTypes[wt.WorkTypeID.String()] = fieldOverride{
			Required:     wt.IsRequired,
			Description:  wt.Description,
			RendererType: wt.RendererType,
		}
	}
	return j
}

// canonical gives the resource's form of a field Jira stores. A field limited to
// some work types takes, for each setting, the value most of those work types
// share (on a tie, the value of the lowest work type ID), and keeps an override
// for each work type that differs.
func (j jiraSchemeField) canonical() schemeField {
	f := schemeField{AvailableOn: j.AvailableOn}
	types := j.AvailableOn
	if j.AvailableOn == nil {
		f.Values = j.Defaults
		types = sortedKeys(j.WorkTypes)
	} else {
		required := make([]bool, len(types))
		descriptions := make([]string, len(types))
		renderers := make([]string, len(types))
		for i, t := range types {
			v := j.effective(t)
			required[i], descriptions[i], renderers[i] = v.Required, v.Description, v.RendererType
		}
		f.Values = fieldValues{
			Required:     mostCommon(required),
			Description:  mostCommon(descriptions),
			RendererType: mostCommon(renderers),
		}
	}

	for _, t := range types {
		v := j.effective(t)
		var o fieldOverride
		if v.Required != f.Values.Required {
			o.Required = &v.Required
		}
		if v.Description != f.Values.Description {
			o.Description = &v.Description
		}
		if v.RendererType != f.Values.RendererType {
			o.RendererType = &v.RendererType
		}
		if o.empty() {
			continue
		}
		if f.Overrides == nil {
			f.Overrides = map[string]fieldOverride{}
		}
		f.Overrides[t] = o
	}
	return f
}

// resolve reports whether f gives every work type the settings Jira gives it, and
// returns f with a renderer type the plan left to Jira filled in from Jira.
func resolve(f schemeField, j jiraSchemeField) (schemeField, bool) {
	if !slices.Equal(f.AvailableOn, j.AvailableOn) {
		return f, false
	}

	var types []string
	if j.AvailableOn != nil {
		types = j.AvailableOn
		for t := range f.Overrides {
			if !slices.Contains(types, t) {
				return f, false
			}
		}
	} else {
		types = append([]string{""}, sortedKeys(f.Overrides)...)
		for _, t := range sortedKeys(j.WorkTypes) {
			if _, ok := f.Overrides[t]; !ok {
				types = append(types, t)
			}
		}
	}

	renderer := ""
	rendererSet := false
	for _, t := range types {
		want, got := f.effective(t), j.effective(t)
		if want.Required != got.Required || want.Description != got.Description {
			return f, false
		}
		if !f.rendererUnknownOn(t) {
			if want.RendererType != got.RendererType {
				return f, false
			}
			continue
		}
		if rendererSet && got.RendererType != renderer {
			return f, false
		}
		renderer, rendererSet = got.RendererType, true
	}

	if f.RendererUnknown {
		if !rendererSet {
			renderer = j.canonical().Values.RendererType
		}
		f.Values.RendererType = renderer
		f.RendererUnknown = false
	}
	return f, true
}

// fieldMembership is what must change about which fields a scheme has, and on
// which work types: fields to remove, and fields to add or limit afresh with the
// work types they go on (nil for every work type).
type fieldMembership struct {
	Remove    []string
	Associate map[string][]string
}

func (m fieldMembership) empty() bool {
	return len(m.Remove) == 0 && len(m.Associate) == 0
}

// planMembership compares the fields a scheme should have with Jira's. A locked or
// hidden field that the plan leaves out stays in the scheme: Jira keeps it there.
func planMembership(desired map[string]schemeField, current map[string]jiraSchemeField) fieldMembership {
	m := fieldMembership{Associate: map[string][]string{}}
	for _, id := range sortedKeys(current) {
		j := current[id]
		if _, ok := desired[id]; !ok && !j.Locked && !j.Hidden {
			m.Remove = append(m.Remove, id)
		}
	}
	for id, f := range desired {
		j, ok := current[id]
		if !ok || !slices.Equal(f.AvailableOn, j.AvailableOn) {
			m.Associate[id] = f.AvailableOn
		}
	}
	return m
}

// fieldParamUpdate is one field's entry in PUT /config/fieldschemes/fields/parameters.
type fieldParamUpdate struct {
	SchemeIDs          []json.Number                  `json:"schemeIds"`
	Parameters         *fieldSchemeAPIParams          `json:"parameters,omitempty"`
	WorkTypeParameters []fieldSchemeAPIWorkTypeParams `json:"workTypeParameters,omitempty"`
}

// fieldParamRemoval is one entry of DELETE /config/fieldschemes/fields/parameters:
// work type overrides to drop.
type fieldParamRemoval struct {
	SchemeID    json.Number   `json:"schemeId"`
	WorkTypeIDs []json.Number `json:"workTypeIds"`
	Parameters  []string      `json:"parameters"`
}

// fieldParamRemovals are one field's override removals.
type fieldParamRemovals struct {
	FieldID  string
	Removals []fieldParamRemoval
}

// planParameters compares the settings the fields should have with Jira's, once
// the fields are in the scheme on the right work types. It sends only real
// changes: Jira refuses even an unchanged value for a setting it locks.
func planParameters(schemeID string, desired map[string]schemeField, current map[string]jiraSchemeField) (map[string]fieldParamUpdate, []fieldParamRemovals, error) {
	updates := map[string]fieldParamUpdate{}
	var removals []fieldParamRemovals
	scheme := json.Number(schemeID)

	for _, id := range sortedKeys(desired) {
		f := desired[id]
		j, ok := current[id]
		if !ok || !slices.Equal(f.AvailableOn, j.AvailableOn) {
			return nil, nil, fmt.Errorf("field %s is not in the field scheme on the planned work types", id)
		}

		update := fieldParamUpdate{SchemeIDs: []json.Number{scheme}}
		var fieldRemovals []fieldParamRemoval

		if j.AvailableOn != nil {
			for _, t := range j.AvailableOn {
				want, got := f.effective(t), j.effective(t)
				params := changedParams(want, got, f.rendererUnknownOn(t))
				if params != nil {
					update.WorkTypeParameters = append(update.WorkTypeParameters,
						fieldSchemeAPIWorkTypeParams{WorkTypeID: json.Number(t), fieldSchemeAPIParams: *params})
				}
			}
		} else {
			want := f.Values
			if f.RendererUnknown {
				want.RendererType = j.Defaults.RendererType
			}
			update.Parameters = changedParams(want, j.Defaults, false)

			types := sortedKeys(f.Overrides)
			for _, t := range sortedKeys(j.WorkTypes) {
				if _, ok := f.Overrides[t]; !ok {
					types = append(types, t)
				}
			}
			for _, t := range types {
				set, drop := overrideChanges(f.Overrides[t], j.WorkTypes[t], want)
				if set != nil {
					update.WorkTypeParameters = append(update.WorkTypeParameters,
						fieldSchemeAPIWorkTypeParams{WorkTypeID: json.Number(t), fieldSchemeAPIParams: *set})
				}
				if len(drop) > 0 {
					fieldRemovals = append(fieldRemovals, fieldParamRemoval{
						SchemeID:    scheme,
						WorkTypeIDs: []json.Number{json.Number(t)},
						Parameters:  drop,
					})
				}
			}
		}

		if update.Parameters != nil || len(update.WorkTypeParameters) > 0 {
			updates[id] = update
		}
		if len(fieldRemovals) > 0 {
			removals = append(removals, fieldParamRemovals{FieldID: id, Removals: fieldRemovals})
		}
	}
	return updates, removals, nil
}

// changedParams returns the settings of want that differ from got, or nil.
func changedParams(want, got fieldValues, skipRenderer bool) *fieldSchemeAPIParams {
	var p fieldSchemeAPIParams
	changed := false
	if want.Required != got.Required {
		p.IsRequired = &want.Required
		changed = true
	}
	if want.Description != got.Description {
		p.Description = &want.Description
		changed = true
	}
	if !skipRenderer && want.RendererType != got.RendererType {
		p.RendererType = &want.RendererType
		changed = true
	}
	if !changed {
		return nil
	}
	return &p
}

// overrideChanges compares a work type's planned override of a field available on
// every work type with the one Jira stores, given the field's planned settings. It
// returns the attributes to set and the ones to drop. A planned override equal to
// the field's setting is no override: Jira does not store one. A stored override
// equal to the field's setting is left alone, since it changes nothing.
func overrideChanges(want, got fieldOverride, defaults fieldValues) (*fieldSchemeAPIParams, []string) {
	var set fieldSchemeAPIParams
	changed := false
	var drop []string

	if want.Required != nil && *want.Required == defaults.Required {
		want.Required = nil
	}
	if want.Description != nil && *want.Description == defaults.Description {
		want.Description = nil
	}
	if want.RendererType != nil && *want.RendererType == defaults.RendererType {
		want.RendererType = nil
	}

	switch {
	case want.Required != nil && (got.Required == nil || *got.Required != *want.Required):
		set.IsRequired, changed = want.Required, true
	case want.Required == nil && got.Required != nil && *got.Required != defaults.Required:
		drop = append(drop, fieldParamRequired)
	}
	switch {
	case want.Description != nil && (got.Description == nil || *got.Description != *want.Description):
		set.Description, changed = want.Description, true
	case want.Description == nil && got.Description != nil && *got.Description != defaults.Description:
		drop = append(drop, fieldParamDesc)
	}
	switch {
	case want.RendererType != nil && (got.RendererType == nil || *got.RendererType != *want.RendererType):
		set.RendererType, changed = want.RendererType, true
	case want.RendererType == nil && got.RendererType != nil && *got.RendererType != defaults.RendererType:
		drop = append(drop, fieldParamRenderer)
	}

	if !changed {
		return nil, drop
	}
	return &set, drop
}

// fieldSchemeAPI reads and writes field schemes.
type fieldSchemeAPI struct {
	client *atlassian.Client
}

// get returns a scheme, or nil when Jira has none with the ID.
func (a fieldSchemeAPI) get(ctx context.Context, id string) (*fieldSchemeAPIScheme, error) {
	var scheme fieldSchemeAPIScheme
	status, err := a.client.GetWithStatus(ctx, fieldSchemePath(id), &scheme)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	return &scheme, nil
}

// fields returns a scheme's fields by field ID, or nil when Jira has no scheme
// with the ID.
func (a fieldSchemeAPI) fields(ctx context.Context, id string) (map[string]jiraSchemeField, error) {
	values, status, err := a.client.GetAllPagesWithStatus(ctx, fieldSchemePath(id)+"/fields")
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	fields := make(map[string]jiraSchemeField, len(values))
	for _, raw := range values {
		var api fieldSchemeAPIField
		if err := json.Unmarshal(raw, &api); err != nil {
			return nil, fmt.Errorf("parsing field scheme field: %w", err)
		}
		fields[api.FieldID] = toJiraSchemeField(api)
	}
	return fields, nil
}

// list returns every field scheme.
func (a fieldSchemeAPI) list(ctx context.Context, query string) ([]fieldSchemeAPIScheme, error) {
	path := fieldSchemesPath
	if query != "" {
		path += "?query=" + atlassian.QueryEscape(query)
	}
	values, err := a.client.GetAllPages(ctx, path)
	if err != nil {
		return nil, err
	}
	schemes := make([]fieldSchemeAPIScheme, 0, len(values))
	for _, raw := range values {
		var s fieldSchemeAPIScheme
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("parsing field scheme: %w", err)
		}
		schemes = append(schemes, s)
	}
	return schemes, nil
}

// applyFields makes a scheme's fields match the plan: it removes, adds and limits
// fields, then changes their settings. It re-reads the fields after any change of
// which work types a field is on, because Jira resets settings then.
func (a fieldSchemeAPI) applyFields(ctx context.Context, schemeID string, desired map[string]schemeField) error {
	current, err := a.fields(ctx, schemeID)
	if err != nil {
		return fmt.Errorf("reading the field scheme's fields: %w", err)
	}
	if current == nil {
		return fmt.Errorf("field scheme %s not found", schemeID)
	}

	m := planMembership(desired, current)
	if err := a.removeFields(ctx, schemeID, m.Remove); err != nil {
		return err
	}
	if err := a.associateFields(ctx, schemeID, m.Associate); err != nil {
		return err
	}
	if !m.empty() {
		if current, err = a.fields(ctx, schemeID); err != nil {
			return fmt.Errorf("reading the field scheme's fields: %w", err)
		}
		if current == nil {
			return fmt.Errorf("field scheme %s not found", schemeID)
		}
	}

	updates, removals, err := planParameters(schemeID, desired, current)
	if err != nil {
		return err
	}
	if err := a.updateParameters(ctx, updates); err != nil {
		return err
	}
	return a.removeParameters(ctx, removals)
}

func (a fieldSchemeAPI) removeFields(ctx context.Context, schemeID string, fieldIDs []string) error {
	for _, batch := range chunk(fieldIDs, fieldSchemeBatchSize) {
		body := map[string]any{}
		for _, id := range batch {
			body[id] = map[string]any{"schemeIds": []json.Number{json.Number(schemeID)}}
		}
		if err := fieldSchemeBulk(ctx, a.client, http.MethodDelete, fieldSchemeFieldsPath, body); err != nil {
			return fmt.Errorf("removing fields from the field scheme: %w", err)
		}
	}
	return nil
}

func (a fieldSchemeAPI) associateFields(ctx context.Context, schemeID string, fields map[string][]string) error {
	type item struct {
		SchemeIDs             []json.Number `json:"schemeIds"`
		RestrictedToWorkTypes []json.Number `json:"restrictedToWorkTypes,omitempty"`
	}
	for _, batch := range chunk(sortedKeys(fields), fieldSchemeBatchSize) {
		body := map[string][]item{}
		for _, id := range batch {
			it := item{SchemeIDs: []json.Number{json.Number(schemeID)}}
			for _, t := range fields[id] {
				it.RestrictedToWorkTypes = append(it.RestrictedToWorkTypes, json.Number(t))
			}
			body[id] = []item{it}
		}
		if err := fieldSchemeBulk(ctx, a.client, http.MethodPut, fieldSchemeFieldsPath, body); err != nil {
			return fmt.Errorf("adding fields to the field scheme: %w", err)
		}
	}
	return nil
}

func (a fieldSchemeAPI) updateParameters(ctx context.Context, updates map[string]fieldParamUpdate) error {
	for _, batch := range chunk(sortedKeys(updates), fieldSchemeBatchSize) {
		body := map[string][]fieldParamUpdate{}
		for _, id := range batch {
			body[id] = []fieldParamUpdate{updates[id]}
		}
		if err := fieldSchemeBulk(ctx, a.client, http.MethodPut, fieldSchemeParametersPath, body); err != nil {
			return fmt.Errorf("changing field settings in the field scheme: %w", err)
		}
	}
	return nil
}

// removeParameters drops work type overrides. Jira counts a request's removals as
// work types times parameter names, and allows fieldSchemeBatchSize of them.
func (a fieldSchemeAPI) removeParameters(ctx context.Context, removals []fieldParamRemovals) error {
	body := map[string][]fieldParamRemoval{}
	count := 0
	send := func() error {
		if len(body) == 0 {
			return nil
		}
		if err := fieldSchemeBulk(ctx, a.client, http.MethodDelete, fieldSchemeParametersPath, body); err != nil {
			return fmt.Errorf("removing work type settings from the field scheme: %w", err)
		}
		body, count = map[string][]fieldParamRemoval{}, 0
		return nil
	}
	for _, r := range removals {
		for _, removal := range r.Removals {
			n := len(removal.WorkTypeIDs) * len(removal.Parameters)
			if count+n > fieldSchemeBatchSize {
				if err := send(); err != nil {
					return err
				}
			}
			body[r.FieldID] = append(body[r.FieldID], removal)
			count += n
		}
	}
	return send()
}

// projectScheme returns the ID of the field scheme a project uses, or "" when Jira
// reports none (for example, the project is gone).
func (a fieldSchemeAPI) projectScheme(ctx context.Context, projectID string) (string, error) {
	values, err := a.client.GetAllPages(ctx, fieldSchemeProjectsPath+"?projectId="+atlassian.QueryEscape(projectID))
	if err != nil {
		return "", err
	}
	for _, raw := range values {
		var entry struct {
			ProjectID json.Number `json:"projectId"`
			SchemeID  json.Number `json:"schemeId"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return "", fmt.Errorf("parsing project field scheme: %w", err)
		}
		if entry.ProjectID.String() == projectID {
			return entry.SchemeID.String(), nil
		}
	}
	return "", nil
}

// assignProject makes a project use a field scheme. Jira replaces the scheme the
// project used before.
func (a fieldSchemeAPI) assignProject(ctx context.Context, projectID, schemeID string) error {
	body := map[string]any{
		schemeID: map[string]any{"projectIds": []json.Number{json.Number(projectID)}},
	}
	return fieldSchemeBulk(ctx, a.client, http.MethodPut, fieldSchemeProjectsPath, body)
}

// defaultSchemeID returns the ID of the scheme Jira marks as its default.
func (a fieldSchemeAPI) defaultSchemeID(ctx context.Context) (string, error) {
	schemes, err := a.list(ctx, "")
	if err != nil {
		return "", err
	}
	for _, s := range schemes {
		if s.IsDefault {
			return s.ID.String(), nil
		}
	}
	return "", fmt.Errorf("no field scheme is marked as the default")
}

// fieldSchemeBulkResult is one result of a field scheme bulk request. Errors are
// strings, except in parameter removals, where they are objects.
type fieldSchemeBulkResult struct {
	FieldID     string          `json:"fieldId"`
	ProjectID   json.Number     `json:"projectId"`
	WorkTypeID  json.Number     `json:"workTypeId"`
	WorkTypeIDs []json.Number   `json:"workTypeIds"`
	Success     bool            `json:"success"`
	Error       json.RawMessage `json:"error"`
}

// fieldSchemeBulk sends a field scheme bulk request. Jira answers 200 or 204 when
// everything applied, 207 when some items failed and 400 when all did, listing a
// result per item. Any failed item makes this an error.
func fieldSchemeBulk(ctx context.Context, client *atlassian.Client, method, path string, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}
	resp, err := client.Do(ctx, method, path, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s %s: reading response (status %d): %w", method, path, resp.StatusCode, err)
	}

	var parsed struct {
		Results       []fieldSchemeBulkResult `json:"results"`
		ErrorMessages []string                `json:"errorMessages"`
	}
	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	// A success may come without a body (204). Any body it has must be read, so
	// that a failure listed in it is never missed.
	if len(bytes.TrimSpace(respBody)) > 0 {
		if err := json.Unmarshal(respBody, &parsed); err != nil && success {
			return fmt.Errorf("%s %s: decoding response (status %d): %w", method, path, resp.StatusCode, err)
		}
	}

	var failures []string
	for _, r := range parsed.Results {
		if !r.Success {
			failures = append(failures, describeBulkFailure(r))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s %s: %s", method, path, strings.Join(failures, "; "))
	}
	if !success {
		return fmt.Errorf("%s %s: unexpected status %d: %s", method, path, resp.StatusCode, string(respBody))
	}
	// 207 means some items failed. Without a failed result to report, the outcome
	// is unknown, so it is not taken as a success.
	if resp.StatusCode == http.StatusMultiStatus {
		return fmt.Errorf("%s %s: Jira reported a partial failure but listed no failed item: %s",
			method, path, string(respBody))
	}
	return nil
}

func describeBulkFailure(r fieldSchemeBulkResult) string {
	message := string(r.Error)
	var s string
	var obj struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	switch {
	case json.Unmarshal(r.Error, &s) == nil:
		message = s
	case json.Unmarshal(r.Error, &obj) == nil && obj.Message != "":
		message = obj.Message
	case len(r.Error) == 0:
		message = "failed"
	}

	subject := r.FieldID
	if subject == "" && r.ProjectID != "" {
		subject = "project " + r.ProjectID.String()
	}
	if r.WorkTypeID != "" {
		subject += " (work type " + r.WorkTypeID.String() + ")"
	} else if len(r.WorkTypeIDs) > 0 {
		ids := make([]string, len(r.WorkTypeIDs))
		for i, id := range r.WorkTypeIDs {
			ids[i] = id.String()
		}
		subject += " (work types " + strings.Join(ids, ", ") + ")"
	}
	if subject == "" {
		return message
	}
	return subject + ": " + message
}

// sortWorkTypes sorts numeric work type IDs by value.
func sortWorkTypes(ids []string) {
	sort.Slice(ids, func(i, k int) bool {
		if len(ids[i]) != len(ids[k]) {
			return len(ids[i]) < len(ids[k])
		}
		return ids[i] < ids[k]
	})
}

// sortedKeys returns a map's keys, sorted as work type IDs: by value when numeric.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortWorkTypes(keys)
	return keys
}

// mostCommon returns the value that occurs most often, the first of them on a tie.
func mostCommon[T comparable](values []T) T {
	var best T
	bestCount := 0
	counts := map[T]int{}
	for _, v := range values {
		counts[v]++
	}
	for _, v := range values {
		if counts[v] > bestCount {
			best, bestCount = v, counts[v]
		}
	}
	return best
}

// chunk splits values into slices of at most size.
func chunk[T any](values []T, size int) [][]T {
	var chunks [][]T
	for len(values) > size {
		chunks = append(chunks, values[:size])
		values = values[size:]
	}
	if len(values) > 0 {
		chunks = append(chunks, values)
	}
	return chunks
}
