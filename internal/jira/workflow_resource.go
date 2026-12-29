package jira

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &workflowResource{}
	_ resource.ResourceWithImportState    = &workflowResource{}
	_ resource.ResourceWithModifyPlan     = &workflowResource{}
	_ resource.ResourceWithValidateConfig = &workflowResource{}
)

// NewWorkflowResource returns a new workflow resource.
func NewWorkflowResource() resource.Resource {
	return &workflowResource{}
}

type workflowResource struct {
	client *atlassian.Client
}

type workflowResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	Statuses         types.List   `tfsdk:"statuses"`
	StatusProperties types.Map    `tfsdk:"status_properties"`
	Transitions      types.Map    `tfsdk:"transitions"`
	StatusMappings   types.Set    `tfsdk:"status_mappings"`
	ChangeSummary    types.String `tfsdk:"change_summary"`
	Version          types.Object `tfsdk:"version"`
}

// statusPropertiesType is the type of status_properties: each status's
// properties, by status ID.
var statusPropertiesType = types.MapType{ElemType: types.StringType}

// noControlCharacters matches text without control characters, which Jira
// refuses in a change summary.
var noControlCharacters = regexp.MustCompile(`^[^\x00-\x1f\x7f]*$`)

// API request/response types

// workflowCreateRequest represents the POST /rest/api/3/workflows/create request body.
// Jira removed the legacy POST /rest/api/3/workflow endpoint (it now answers 405).
type workflowCreateRequest struct {
	Scope     workflowScope          `json:"scope"`
	Statuses  []workflowCreateStatus `json:"statuses"`
	Workflows []workflowCreateItem   `json:"workflows"`
}

type workflowScope struct {
	Type string `json:"type"`
}

// workflowCreateStatus reuses an existing status. Jira requires name and
// statusCategory even then, so they are sent as they are now, unchanged.
type workflowCreateStatus struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	StatusCategory  string `json:"statusCategory"`
	StatusReference string `json:"statusReference"`
}

// workflowCreateItem is the workflow to create. Its transitions take the same
// shape as in the bulk update.
type workflowCreateItem struct {
	Name        string                    `json:"name"`
	Description string                    `json:"description,omitempty"`
	Statuses    []workflowCreateStatusRef `json:"statuses"`
	Transitions []workflowTransitionAPI   `json:"transitions"`
}

type workflowCreateStatusRef struct {
	StatusReference string            `json:"statusReference"`
	Properties      map[string]string `json:"properties"`
}

// workflowCreateResponse represents the POST /rest/api/3/workflows/create response.
type workflowCreateResponse struct {
	Workflows []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"workflows"`
}

func (r *workflowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_workflow"
}

func (r *workflowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud workflow: its name, description, statuses, status properties " +
			"and transitions. A change to an existing workflow is an in-place update, never a replacement. " +
			"The provider sends the whole workflow to Jira's bulk update API once Jira has validated it, and " +
			"keeps what it does not manage as Jira holds it: the diagram layout, status approvals and the IDs " +
			"of rules that stay. A transition's screen is managed through its `screen_id`, or `screen_rule` " +
			"for an app's screen. " +
			"Jira applies the update to the live workflow, even when projects use it, with no draft " +
			"workflow scheme. Removing a status from a workflow that projects use moves the issues in it " +
			"as `status_mappings` says. A new `name` is refused before Jira changes anything, because " +
			"Jira's API cannot rename a workflow. " +
			"A new workflow is created in one request with its statuses and its `transitions`, which keep " +
			"their configured IDs, once Jira has validated it. Without `transitions`, a new workflow gets " +
			"only an initial transition into the first status, and Jira warns that the other statuses " +
			"cannot be reached. The provider sends no diagram layout, so a new workflow's statuses have " +
			"none until they are arranged in Jira's workflow editor.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The entity ID (UUID) of the workflow.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the workflow. Jira's API cannot rename a workflow, so a plan " +
					"that changes it fails; rename the workflow in Jira, then change this to match.",
				Required: true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the workflow.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"statuses": schema.ListAttribute{
				Description: "The IDs of the statuses the workflow uses. When `transitions` is left out, a new " +
					"workflow's initial transition goes to the first. When the workflow is read, the order in " +
					"state is kept if Jira holds the same statuses; an import takes Jira's order. A status can " +
					"be added to a workflow in use. Removing one from a workflow that projects use needs a " +
					"`status_mappings` entry for it.",
				Required:    true,
				ElementType: types.StringType,
			},
			"status_properties": schema.MapAttribute{
				Description: "The properties of the workflow's statuses, keyed by status ID, such as " +
					"`jira.issue.editable = \"false\"` to stop issues in a status from being edited. Leave it " +
					"out to ignore them; they are still read into state, and an update keeps them as Jira holds " +
					"them. When set, it is the whole set: a status left out has no properties, and an update " +
					"removes any it has. A new workflow left without it has none. A status with no properties " +
					"is not listed, so each entry needs at least one property.",
				ElementType: statusPropertiesType,
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Map{
					mapvalidator.KeysAre(stringvalidator.RegexMatches(numericIDPattern,
						"must be a status ID: digits only")),
					mapvalidator.ValueMapsAre(mapvalidator.SizeAtLeast(1)),
				},
			},
			"transitions": workflowTransitionsAttribute(),
			"status_mappings": schema.SetNestedAttribute{
				Description: "Where the issues go when an update removes their status from a workflow that " +
					"projects use. Each entry moves the issues in one removed status to a status the workflow " +
					"keeps, in every project and issue type that uses the workflow. Each removed status needs " +
					"an entry, even one no issue is in, and the update fails before Jira changes anything " +
					"when one is missing. The provider sends only the entries Jira needs, " +
					"with a warning about the others. Jira does not keep them, so they are not read back or " +
					"imported, and changing only them changes nothing in Jira. Remove them once the change is " +
					"applied: entries left in the configuration apply to any later change that removes the " +
					"same status, which then does not stop to ask for one.",
				Optional: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"old_status_id": schema.StringAttribute{
							Description: "The ID of the status the update removes.",
							Required:    true,
						},
						"new_status_id": schema.StringAttribute{
							Description: "The ID of the status the issues move to. It must be one of `statuses`.",
							Required:    true,
						},
					},
				},
			},
			"change_summary": schema.StringAttribute{
				Description: "A description of the change, shown against the new version in the workflow's " +
					"history. Every update the provider makes sends it, so change it with the change it " +
					"describes. Jira takes it only on updates and does not return it, so it is not read back " +
					"or imported, and changing only it changes nothing in Jira.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(2048),
					stringvalidator.RegexMatches(noControlCharacters, "must not contain control characters"),
				},
			},
			"version": schema.SingleNestedAttribute{
				Description: "The workflow's current version. Jira needs it to update the workflow.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"id": schema.StringAttribute{
						Description: "The version's ID.",
						Computed:    true,
					},
					"number": schema.Int64Attribute{
						Description: "The version number. Jira raises it on every change.",
						Computed:    true,
					},
				},
			},
		},
	}
}

// ValidateConfig refuses two status mappings for the same status, a mapping
// that moves issues to the status they are in, one that moves them to a
// status the workflow does not have, and properties for a status the workflow
// does not have. It skips values not known at plan.
func (r *workflowResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// The statuses, when every one is known.
	var statuses []string
	var statusList types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("statuses"), &statusList)...)
	if resp.Diagnostics.HasError() {
		return
	}
	statusesKnown := !statusList.IsNull() && !statusList.IsUnknown()
	for _, element := range statusList.Elements() {
		id, ok := knownString(element)
		if !ok {
			statusesKnown = false
			break
		}
		statuses = append(statuses, id)
	}

	var properties types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("status_properties"), &properties)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if statusesKnown && !properties.IsNull() && !properties.IsUnknown() {
		for _, id := range slices.Sorted(maps.Keys(properties.Elements())) {
			if !slices.Contains(statuses, id) {
				resp.Diagnostics.AddAttributeError(path.Root("status_properties"), "Invalid status properties",
					fmt.Sprintf("status_properties sets properties of status %s, which is not one of the "+
						"workflow's statuses. Add it to statuses, or remove its entry.", id))
			}
		}
	}

	var mappings types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("status_mappings"), &mappings)...)
	if resp.Diagnostics.HasError() || mappings.IsNull() || mappings.IsUnknown() {
		return
	}

	seen := map[string]bool{}
	for _, element := range mappings.Elements() {
		obj, ok := element.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}
		attrs := obj.Attributes()
		oldStatus, oldOK := knownString(attrs["old_status_id"])
		newStatus, newOK := knownString(attrs["new_status_id"])
		if oldOK && seen[oldStatus] {
			resp.Diagnostics.AddAttributeError(path.Root("status_mappings"), "Duplicate status mapping",
				fmt.Sprintf("status_mappings moves the issues in status %s more than once. Keep one entry for them.", oldStatus))
		}
		if oldOK {
			seen[oldStatus] = true
		}
		switch {
		case oldOK && newOK && oldStatus == newStatus:
			resp.Diagnostics.AddAttributeError(path.Root("status_mappings"), "Invalid status mapping",
				fmt.Sprintf("status_mappings moves the issues in status %s to the same status. Map them to "+
					"a status the workflow keeps.", oldStatus))
		case newOK && statusesKnown && !slices.Contains(statuses, newStatus):
			resp.Diagnostics.AddAttributeError(path.Root("status_mappings"), "Invalid status mapping",
				fmt.Sprintf("status_mappings moves issues to status %s, which is not one of the workflow's "+
					"statuses. Map them to a status the workflow keeps.", newStatus))
		}
	}
}

func (r *workflowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*atlassian.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *atlassian.Client, got: %T", req.ProviderData),
		)
		return
	}

	r.client = client
}

// Create makes the workflow, with its statuses and transitions, in one call to
// POST /rest/api/3/workflows/create. Configured transitions are sent with
// their IDs, converted as Update converts them, after Jira has validated the
// request: a refused workflow is reported with each problem Jira finds, and
// nothing is created. Once Jira has made the workflow, its ID is in state, so
// a create that fails after that leaves a tainted workflow Terraform replaces.
func (r *workflowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Extract status IDs from the plan list
	var statusIDs []string
	resp.Diagnostics.Append(plan.Statuses.ElementsAs(ctx, &statusIDs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(statusIDs) == 0 {
		resp.Diagnostics.AddError("Invalid workflow configuration", "At least one status is required")
		return
	}

	// A new workflow has no issues to move.
	mappings, diags := configuredStatusMappings(ctx, plan.StatusMappings)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(mappings) > 0 {
		resp.Diagnostics.Append(statusMappingsNotNeeded(mappings))
	}

	// Transitions left out of the configuration are unknown in the plan: the
	// workflow then gets only an initial transition into the first status.
	withTransitions := !plan.Transitions.IsNull() && !plan.Transitions.IsUnknown()
	transitions := []workflowTransitionAPI{initialWorkflowTransition(statusIDs[0])}
	if withTransitions {
		var planned map[string]workflowTransitionValue
		resp.Diagnostics.Append(plan.Transitions.ElementsAs(ctx, &planned, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		transitions = transitionsToAPI(planned, nil, nil)
	}

	// Status properties left out of the configuration are unknown in the
	// plan: the new workflow's statuses then have none.
	withProperties := !plan.StatusProperties.IsNull() && !plan.StatusProperties.IsUnknown()
	var properties map[string]map[string]string
	if withProperties {
		resp.Diagnostics.Append(plan.StatusProperties.ElementsAs(ctx, &properties, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	statuses, err := r.getStatuses(ctx, statusIDs)
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow statuses", err.Error())
		return
	}

	body := newWorkflowCreateRequest(plan.Name.ValueString(), plan.Description.ValueString(), statuses,
		properties, transitions)

	resp.Diagnostics.Append(r.validateCreate(ctx, body)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result workflowCreateResponse
	err = r.client.Post(ctx, "/rest/api/3/workflows/create", body, &result)
	if err != nil {
		resp.Diagnostics.AddError("Error creating workflow", err.Error())
		return
	}

	if len(result.Workflows) != 1 || result.Workflows[0].ID == "" {
		resp.Diagnostics.AddError("Error creating workflow",
			fmt.Sprintf("expected one created workflow with an ID, got %d", len(result.Workflows)))
		return
	}

	id := result.Workflows[0].ID
	plan.ID = types.StringValue(id)

	// Keep the new workflow in state before reading it back. If the read-back
	// fails, Terraform then holds a tainted workflow it can replace, instead of
	// losing one whose name the next create would collide with.
	resp.Diagnostics.Append(resp.State.Set(ctx, createdWorkflowState(plan))...)
	if resp.Diagnostics.HasError() {
		return
	}
	readFailed := fmt.Sprintf("Workflow %s was created and is tainted, so the next apply replaces it. ", id)

	// Read the workflow back for the values Jira sets: its version, and its
	// transitions as Jira stores them.
	found, statusRefs, err := r.fetchWorkflow(ctx, workflowReadRequest{WorkflowIDs: []string{id}})
	if err != nil {
		resp.Diagnostics.AddError("Error reading created workflow", readFailed+err.Error())
		return
	}
	if found == nil {
		resp.Diagnostics.AddError("Error reading created workflow", readFailed+"Jira did not return it.")
		return
	}

	planned, plannedProperties := plan.Transitions, plan.StatusProperties
	resp.Diagnostics.Append(applyWorkflowRead(ctx, &plan, found, statusRefs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if withProperties && !plannedProperties.Equal(plan.StatusProperties) {
		resp.Diagnostics.AddAttributeError(path.Root("status_properties"),
			fmt.Sprintf("Jira stores the status properties of workflow %q differently", plan.Name.ValueString()),
			fmt.Sprintf("Workflow %s was created, but Jira stores its status properties differently from the "+
				"configuration. State holds them as Jira stores them, so terraform state show lists them. The "+
				"workflow is tainted, so the next apply replaces it; to keep it, make the configuration match "+
				"and untaint it.", id))
	}
	if withTransitions {
		if differences := transitionDifferences(planned, plan.Transitions); len(differences) > 0 {
			resp.Diagnostics.AddAttributeError(path.Root("transitions"),
				fmt.Sprintf("Jira stores the transitions of workflow %q differently", plan.Name.ValueString()),
				fmt.Sprintf("Workflow %s was created, but Jira stores these transitions differently from the "+
					"configuration:\n- %s\n\nJira often stores rule parameters that the configuration leaves "+
					"out, with empty values. State holds the transitions as Jira stores them, so terraform "+
					"state show lists them. The workflow is tainted, so the next apply replaces it; to keep it, "+
					"make the configuration match and untaint it.",
					id, strings.Join(differences, "\n- ")))
		}
	}
}

// createdWorkflowState is the plan with the new workflow's ID, saved before
// the read-back. State cannot hold unknown values, so the version, and status
// properties and transitions left out of the configuration, are null until
// Jira's are read.
func createdWorkflowState(plan workflowResourceModel) workflowResourceModel {
	state := plan
	state.Version = types.ObjectNull(workflowVersionAttrTypes)
	if state.StatusProperties.IsUnknown() {
		state.StatusProperties = types.MapNull(statusPropertiesType)
	}
	if state.Transitions.IsUnknown() {
		state.Transitions = types.MapNull(workflowTransitionObjectType())
	}
	return state
}

// statusLookupBatch is the most IDs GET /rest/api/3/statuses accepts in one call.
const statusLookupBatch = 50

// getStatuses fetches the given statuses in order. The create call needs each
// status's name and category, not only its ID.
func (r *workflowResource) getStatuses(ctx context.Context, ids []string) ([]statusAPIItem, error) {
	byID := make(map[string]statusAPIItem, len(ids))
	for batch := range slices.Chunk(ids, statusLookupBatch) {
		query := make([]string, len(batch))
		for i, id := range batch {
			query[i] = "id=" + atlassian.QueryEscape(id)
		}

		var found []statusAPIItem
		if err := r.client.Get(ctx, "/rest/api/3/statuses?"+strings.Join(query, "&"), &found); err != nil {
			return nil, err
		}
		for _, s := range found {
			byID[s.ID] = s
		}
	}

	statuses := make([]statusAPIItem, len(ids))
	for i, id := range ids {
		s, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("status %q not found", id)
		}
		statuses[i] = s
	}
	return statuses, nil
}

// initialWorkflowTransition is the one transition a new workflow gets when the
// configuration leaves transitions out: it creates the issue in the first status.
func initialWorkflowTransition(toStatusID string) workflowTransitionAPI {
	return workflowTransitionAPI{
		ID:                "1",
		Name:              "Create",
		Type:              "INITIAL",
		ToStatusReference: toStatusID,
		Links:             []workflowTransitionLinkAPI{},
		Validators:        []workflowRuleAPI{},
		Actions:           []workflowRuleAPI{},
		Triggers:          []workflowRuleAPI{},
		Properties:        map[string]string{},
	}
}

// newWorkflowCreateRequest builds a global workflow that reuses existing
// statuses, with the given properties by status ID, and has the given
// transitions. Each status's ID is its statusReference, which Jira accepts for
// company-managed workflows, so the transitions refer to statuses by ID.
func newWorkflowCreateRequest(name, description string, statuses []statusAPIItem,
	properties map[string]map[string]string, transitions []workflowTransitionAPI) workflowCreateRequest {
	createStatuses := make([]workflowCreateStatus, len(statuses))
	statusRefs := make([]workflowCreateStatusRef, len(statuses))
	for i, s := range statuses {
		createStatuses[i] = workflowStatusDefinition(s)
		statusRefs[i] = workflowCreateStatusRef{
			StatusReference: s.ID,
			Properties:      stringMapOrEmpty(properties[s.ID]),
		}
	}

	return workflowCreateRequest{
		Scope:    workflowScope{Type: "GLOBAL"},
		Statuses: createStatuses,
		Workflows: []workflowCreateItem{{
			Name:        name,
			Description: description,
			Statuses:    statusRefs,
			Transitions: transitions,
		}},
	}
}

// validateCreate has Jira check the create request without creating the
// workflow. Jira's errors stop the create; its warnings are passed on.
func (r *workflowResource) validateCreate(ctx context.Context, body workflowCreateRequest) diag.Diagnostics {
	name := body.Workflows[0].Name
	errs, diags, err := r.validateWorkflow(ctx, "/rest/api/3/workflows/create/validation", name, body)
	if err != nil {
		diags.AddError("Error validating workflow creation", "Nothing was created in Jira. "+err.Error())
		return diags
	}
	if len(errs) > 0 {
		diags.AddError(fmt.Sprintf("Jira rejected the creation of workflow %q", name),
			"Nothing was created in Jira. "+workflowProblems(errs))
	}
	return diags
}

// validateWorkflow posts a create or update request to Jira's validation
// endpoint at apiPath, which checks it without making it. It passes Jira's
// warnings on as diagnostics and returns Jira's errors.
func (r *workflowResource) validateWorkflow(ctx context.Context, apiPath, name string, payload interface{}) ([]workflowValidationError, diag.Diagnostics, error) {
	var diags diag.Diagnostics
	request := workflowValidationRequest{
		Payload:           payload,
		ValidationOptions: workflowValidationOptions{Levels: []string{"ERROR", "WARNING"}},
	}
	var result workflowValidationResponse
	if err := r.client.Post(ctx, apiPath, request, &result, atlassian.Idempotent()); err != nil {
		return nil, diags, err
	}

	var errs []workflowValidationError
	for _, e := range result.Errors {
		if e.Level == "WARNING" {
			diags.AddWarning(fmt.Sprintf("Jira warns about workflow %q", name), e.String())
			continue
		}
		errs = append(errs, e)
	}
	return errs, diags, nil
}

// workflowProblems lists Jira's validation errors for a diagnostic.
func workflowProblems(errs []workflowValidationError) string {
	problems := make([]string, len(errs))
	for i, e := range errs {
		problems[i] = "- " + e.String()
	}
	return "Jira found these problems:\n" + strings.Join(problems, "\n")
}

func (r *workflowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, statusIDs, err := r.fetchWorkflow(ctx, workflowReadRequest{WorkflowIDs: []string{state.ID.ValueString()}})
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow", err.Error())
		return
	}

	if found == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(applyWorkflowRead(ctx, &state, found, statusIDs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// fetchWorkflow reads one workflow through the bulk read; see readWorkflow.
func (r *workflowResource) fetchWorkflow(ctx context.Context, body workflowReadRequest) (*workflowReadItem, map[string]string, error) {
	return readWorkflow(ctx, r.client, body)
}

// readWorkflow reads one workflow through the bulk read, POST /rest/api/3/workflows.
// It returns nil when no workflow matches; Jira answers 404 then. It also
// returns the map from status reference to status ID.
func readWorkflow(ctx context.Context, client *atlassian.Client, body workflowReadRequest) (*workflowReadItem, map[string]string, error) {
	var result workflowReadResponse
	status, err := client.PostWithStatus(ctx, "/rest/api/3/workflows", body, &result, atlassian.Idempotent())
	if err != nil {
		return nil, nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil, nil
	}

	for i := range result.Workflows {
		wf := &result.Workflows[i]
		if slices.Contains(body.WorkflowIDs, wf.ID) || slices.Contains(body.WorkflowNames, wf.Name) {
			return wf, workflowStatusIDs(result.Statuses), nil
		}
	}
	return nil, nil, nil
}

// applyWorkflowRead copies a read workflow into the model. It keeps the
// model's status order when Jira holds the same statuses, so a reordering on
// Jira's side does not show up as a change.
func applyWorkflowRead(ctx context.Context, model *workflowResourceModel, found *workflowReadItem, statusIDs map[string]string) diag.Diagnostics {
	var diags diag.Diagnostics

	transitions, err := workflowTransitionsFromAPI(*found, statusIDs)
	if err != nil {
		diags.AddError("Error reading workflow transitions", err.Error())
		return diags
	}
	transitionsValue, err := workflowTransitionsMapValue(ctx, transitions)
	if err != nil {
		diags.AddError("Error reading workflow transitions", err.Error())
		return diags
	}

	statuses := workflowStatusesFromAPI(*found, statusIDs)
	if !model.Statuses.IsNull() && !model.Statuses.IsUnknown() {
		var prior []string
		diags.Append(model.Statuses.ElementsAs(ctx, &prior, false)...)
		if diags.HasError() {
			return diags
		}
		if sameStatusSet(prior, statuses) {
			statuses = prior
		}
	}
	statusList, d := types.ListValueFrom(ctx, types.StringType, statuses)
	diags.Append(d...)

	properties, err := workflowStatusPropertiesFromAPI(*found, statusIDs)
	if err != nil {
		diags.AddError("Error reading workflow status properties", err.Error())
		return diags
	}
	propertiesValue, d := types.MapValueFrom(ctx, statusPropertiesType, properties)
	diags.Append(d...)

	version, d := types.ObjectValueFrom(ctx, workflowVersionAttrTypes, workflowVersionValue{
		ID:     found.Version.ID,
		Number: found.Version.VersionNumber,
	})
	diags.Append(d...)
	if diags.HasError() {
		return diags
	}

	model.ID = types.StringValue(found.ID)
	model.Name = types.StringValue(found.Name)
	model.Description = types.StringValue(found.Description)
	model.Statuses = statusList
	model.StatusProperties = propertiesValue
	model.Transitions = transitionsValue
	model.Version = version
	return diags
}

// ModifyPlan refuses a new name, which Jira's API cannot set, and keeps the
// prior version when nothing Jira holds changes.
//
// When the configuration leaves out transitions, Terraform proposes null for
// them, because their nested attributes are not all computed. The
// transitions' UseStateForUnknown restores them, but the framework has by then
// marked the computed version unknown, which would plan an update with no
// change. The version only changes when the workflow does, so it stays known
// unless another attribute is planned to change. On an update, unconfigured
// transitions must remain unknown so the live values can be saved in state.
// Unconfigured status properties stay as they are unless the statuses change,
// which drops the properties of a status the update removes.
func (r *workflowResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var plan, state workflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name) {
		resp.Diagnostics.Append(workflowRenameError(state.Name.ValueString(), plan.Name.ValueString()))
		return
	}

	if plan.ID.Equal(state.ID) && plan.Name.Equal(state.Name) && plan.Description.Equal(state.Description) &&
		plan.Statuses.Equal(state.Statuses) && plan.StatusProperties.Equal(state.StatusProperties) &&
		plan.Transitions.Equal(state.Transitions) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("version"), state.Version)...)
		return
	}

	var configuredTransitions, configuredProperties types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("transitions"), &configuredTransitions)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("status_properties"), &configuredProperties)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if configuredTransitions.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("transitions"),
			types.MapUnknown(workflowTransitionObjectType()))...)
	}
	if configuredProperties.IsNull() && !plan.Statuses.Equal(state.Statuses) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status_properties"),
			types.MapUnknown(statusPropertiesType))...)
	}
}

// workflowRenameError explains that a workflow cannot be renamed. Jira's bulk
// update takes no name and ignores one, and no other API renames a workflow.
func workflowRenameError(from, to string) diag.Diagnostic {
	return diag.NewAttributeErrorDiagnostic(path.Root("name"),
		"Renaming a workflow is not supported",
		fmt.Sprintf("The configuration renames workflow %q to %q, but Jira's API cannot rename a workflow. "+
			"Nothing was changed in Jira. Rename the workflow in Jira's workflow editor, then change the "+
			"name here to match.", from, to))
}

// Update gives the workflow the planned description, statuses, status
// properties and transitions through POST /rest/api/3/workflows/update. It reads the live
// workflow first, for its version and for what the provider does not manage,
// and has Jira validate the request before sending it, so a refused change
// leaves the workflow as it was.
func (r *workflowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Name.Equal(state.Name) {
		resp.Diagnostics.Append(workflowRenameError(state.Name.ValueString(), plan.Name.ValueString()))
		return
	}

	// A change to status_mappings or change_summary alone changes nothing in
	// Jira. ModifyPlan then keeps the version.
	if plan.Description.Equal(state.Description) && plan.Statuses.Equal(state.Statuses) &&
		plan.StatusProperties.Equal(state.StatusProperties) && plan.Transitions.Equal(state.Transitions) {
		plan.ID = state.ID
		plan.Version = state.Version
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}

	mappings, diags := configuredStatusMappings(ctx, plan.StatusMappings)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var statusIDs []string
	resp.Diagnostics.Append(plan.Statuses.ElementsAs(ctx, &statusIDs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(statusIDs) == 0 {
		resp.Diagnostics.AddError("Invalid workflow configuration", "At least one status is required")
		return
	}

	live, liveIDs, err := r.fetchWorkflow(ctx, workflowReadRequest{WorkflowIDs: []string{state.ID.ValueString()}})
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow before the update", err.Error())
		return
	}
	if live == nil {
		resp.Diagnostics.AddError("Error updating workflow",
			fmt.Sprintf("workflow %s no longer exists in Jira", state.ID.ValueString()))
		return
	}

	// Transitions left out of the configuration keep what Jira holds.
	var configuredTransitions types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("transitions"), &configuredTransitions)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var transitions map[string]workflowTransitionValue
	if configuredTransitions.IsNull() || plan.Transitions.IsNull() || plan.Transitions.IsUnknown() {
		transitions, err = workflowTransitionsFromAPI(*live, liveIDs)
		if err != nil {
			resp.Diagnostics.AddError("Error reading workflow transitions", err.Error())
			return
		}
	} else {
		resp.Diagnostics.Append(plan.Transitions.ElementsAs(ctx, &transitions, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// Status properties left out of the configuration keep what Jira holds.
	var configuredProperties types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("status_properties"), &configuredProperties)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var properties workflowStatusProperties
	if !configuredProperties.IsNull() && !plan.StatusProperties.IsNull() && !plan.StatusProperties.IsUnknown() {
		properties.Manage = true
		resp.Diagnostics.Append(plan.StatusProperties.ElementsAs(ctx, &properties.ByStatusID, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	statuses, err := r.getStatuses(ctx, statusIDs)
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow statuses", err.Error())
		return
	}

	body := newWorkflowUpdateRequest(live, liveIDs, plan.Description.ValueString(), statuses, properties, transitions)
	body.Workflows[0].ChangeSummary = plan.ChangeSummary.ValueString()

	resp.Diagnostics.Append(r.validateUpdate(ctx, &body, live, liveIDs, statusIDs, mappings)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result workflowUpdateResponse
	status, err := r.client.PostWithStatus(ctx, "/rest/api/3/workflows/update", body, &result)
	if status >= http.StatusInternalServerError {
		// The update can move issues, and the client does not send it again.
		err = taskServerError("the update", status, err.Error())
	} else if status == http.StatusNotFound {
		err = fmt.Errorf("the update was refused (HTTP 404): Jira has no workflow %s", live.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating workflow", err.Error())
		return
	}
	if result.TaskID != nil && *result.TaskID != "" {
		if err := r.client.WaitForTask(ctx, *result.TaskID); err != nil {
			resp.Diagnostics.AddError("Error updating workflow",
				fmt.Sprintf("Jira accepted the update and continued it in task %s, which did not complete: %s",
					*result.TaskID, err))
			return
		}
	}

	found, foundIDs, err := r.fetchWorkflow(ctx, workflowReadRequest{WorkflowIDs: []string{live.ID}})
	if err != nil {
		resp.Diagnostics.AddError("Error reading updated workflow", err.Error())
		return
	}
	if found == nil {
		resp.Diagnostics.AddError("Error reading updated workflow",
			fmt.Sprintf("workflow %s was updated but cannot be read back", live.ID))
		return
	}

	resp.Diagnostics.Append(applyWorkflowRead(ctx, &plan, found, foundIDs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// validateUpdate has Jira check the update without making it. Jira's errors
// stop the update; its warnings are passed on. Jira asks for status mappings
// when the update removes statuses from a workflow that projects use. The
// configured status_mappings are then added to body, for every project and
// issue type that uses the workflow and as the workflow's default mappings,
// with the removed statuses added to the request's statuses, and Jira checks
// the update again. A removed status that no entry maps to a
// status the workflow keeps stops the update first.
func (r *workflowResource) validateUpdate(ctx context.Context, body *workflowUpdateRequest, live *workflowReadItem,
	liveIDs map[string]string, planned []string, configured []workflowStatusMappingValue) diag.Diagnostics {
	const validation = "/rest/api/3/workflows/update/validation"
	errs, diags, err := r.validateWorkflow(ctx, validation, live.Name, body)
	if err != nil {
		diags.AddError("Error validating workflow update", "Nothing was changed in Jira. "+err.Error())
		return diags
	}
	removed := removedStatusIDs(live, liveIDs, planned)
	if len(removed) == 0 || !slices.ContainsFunc(errs, isStatusMappingError) {
		if len(errs) > 0 {
			diags.AddError(fmt.Sprintf("Jira rejected the update of workflow %q", live.Name),
				"Nothing was changed in Jira. "+workflowProblems(errs))
			return diags
		}
		if len(configured) > 0 {
			diags.Append(statusMappingsNotNeeded(configured))
		}
		return diags
	}

	// Jira's warnings come again with the second check.
	diags = nil
	mapped := mapRemovedStatuses(removed, planned, configured)
	if len(mapped.missing) > 0 {
		diags.AddAttributeError(path.Root("status_mappings"), "Status mappings needed",
			fmt.Sprintf("The update removes statuses from workflow %q, which projects use, so Jira needs to "+
				"know where their issues go. Add a status_mappings entry for each of these, even one no "+
				"issue is in, with the ID of a status the workflow keeps:\n  %s\nNothing was changed "+
				"in Jira.\n\n%s", live.Name, r.statusLabels(ctx, mapped.missing), workflowProblems(errs)))
		return diags
	}
	if len(mapped.invalid) > 0 {
		entries := make([]string, len(mapped.invalid))
		for i, m := range mapped.invalid {
			entries[i] = m.String()
		}
		diags.AddAttributeError(path.Root("status_mappings"), "Invalid status mapping",
			"These status_mappings entries move issues to a status the workflow will not have:\n  "+
				strings.Join(entries, "\n  ")+"\nMap them to one of its statuses. Nothing was changed in Jira.")
		return diags
	}

	usages, err := r.workflowUsages(ctx, live.ID)
	if err != nil {
		diags.AddError("Error validating workflow update", "Nothing was changed in Jira. "+err.Error())
		return diags
	}
	body.Workflows[0] = body.Workflows[0].withStatusMappings(mapped.migrations, usages)

	// Jira looks for the statuses the mappings move issues out of among the
	// request's statuses only. Without them there, it reports that each one
	// "is not in the original workflow".
	removedStatuses, err := r.getStatuses(ctx, removed)
	if err != nil {
		diags.AddError("Error validating workflow update", "Nothing was changed in Jira. "+err.Error())
		return diags
	}
	for _, s := range removedStatuses {
		body.Statuses = append(body.Statuses, workflowStatusDefinition(s))
	}

	errs, diags, err = r.validateWorkflow(ctx, validation, live.Name, body)
	if err != nil {
		diags.AddError("Error validating workflow update", "Nothing was changed in Jira. "+err.Error())
		return diags
	}
	if len(errs) > 0 {
		diags.AddError(fmt.Sprintf("Jira rejected the update of workflow %q", live.Name),
			"Nothing was changed in Jira. "+workflowProblems(errs))
		return diags
	}
	if len(mapped.unused) > 0 {
		diags.Append(statusMappingsNotNeeded(mapped.unused))
	}
	return diags
}

// isStatusMappingError reports whether Jira's validation error asks for
// status mappings.
func isStatusMappingError(e workflowValidationError) bool {
	return e.Type == "STATUS_MAPPING"
}

func (r *workflowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiPath := fmt.Sprintf("/rest/api/3/workflow/%s", atlassian.PathEscape(state.ID.ValueString()))
	statusCode, err := r.client.DeleteWithStatus(ctx, apiPath)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting workflow", err.Error())
		return
	}

	// 404 means the workflow was already deleted out-of-band; treat as success.
	if statusCode == http.StatusNotFound {
		return
	}
}

// ImportState takes a workflow's entity ID or its name. It looks the ID up
// first, then the name, and stores the entity ID; Read fills in the rest.
func (r *workflowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	found, _, err := r.fetchWorkflow(ctx, workflowReadRequest{WorkflowIDs: []string{req.ID}})
	if err == nil && found == nil {
		found, _, err = r.fetchWorkflow(ctx, workflowReadRequest{WorkflowNames: []string{req.ID}})
	}
	if err != nil {
		resp.Diagnostics.AddError("Error importing workflow", err.Error())
		return
	}
	if found == nil {
		resp.Diagnostics.AddError("Error importing workflow",
			fmt.Sprintf("no workflow has the ID or name %q", req.ID))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), found.ID)...)
}
