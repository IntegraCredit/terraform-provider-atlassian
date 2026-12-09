package jira

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &customFieldContextOptionsResource{}
	_ resource.ResourceWithImportState    = &customFieldContextOptionsResource{}
	_ resource.ResourceWithValidateConfig = &customFieldContextOptionsResource{}
	_ planmodifier.String                 = customFieldContextOptionsIDModifier{}
	_ planmodifier.Map                    = customFieldContextOptionIDsModifier{}
)

// NewCustomFieldContextOptionsResource returns a new resource that manages the ordered
// options of a custom field context.
func NewCustomFieldContextOptionsResource() resource.Resource {
	return &customFieldContextOptionsResource{}
}

type customFieldContextOptionsResource struct {
	client *atlassian.Client
}

type customFieldContextOptionsResourceModel struct {
	ID        types.String `tfsdk:"id"`
	FieldID   types.String `tfsdk:"field_id"`
	ContextID types.String `tfsdk:"context_id"`
	Options   types.List   `tfsdk:"options"`
	OptionIDs types.Map    `tfsdk:"option_ids"`
}

type customFieldContextOptionModel struct {
	Value    types.String `tfsdk:"value"`
	Disabled types.Bool   `tfsdk:"disabled"`
}

// customFieldContextOptionAttrTypes are the attribute types of one element of `options`.
var customFieldContextOptionAttrTypes = map[string]attr.Type{
	"value":    types.StringType,
	"disabled": types.BoolType,
}

// customFieldContextOptionWrite is one option in the body of POST or PUT .../option.
// ID is set only when updating an existing option.
type customFieldContextOptionWrite struct {
	ID       string `json:"id,omitempty"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled"`
}

type customFieldContextOptionsWriteRequest struct {
	Options []customFieldContextOptionWrite `json:"options"`
}

// customFieldContextOptionsMoveRequest is the body of PUT .../option/move. The listed
// options end up in the listed order, starting at Position or right after the option
// After names. A request sets exactly one of the two.
type customFieldContextOptionsMoveRequest struct {
	CustomFieldOptionIDs []string `json:"customFieldOptionIds"`
	Position             string   `json:"position,omitempty"`
	After                string   `json:"after,omitempty"`
}

// customFieldContextOptionsBatch is the most options Jira takes in one request that
// adds, updates or moves options.
const customFieldContextOptionsBatch = 1000

func (r *customFieldContextOptionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_custom_field_context_options"
}

func (r *customFieldContextOptionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages the complete, ordered list of options of a Jira Cloud custom field context, for " +
			"select list, multi-select, radio button and checkbox fields. This resource is authoritative for the " +
			"context: it deletes every option that is not in `options`, adds the missing " +
			"ones and puts them in the listed order. Options are matched by `value`, so changing a value deletes " +
			"the option and adds a new one. Deleting an option removes it from every issue that has it selected. " +
			"Creating the resource, or moving it to another context, fails when that context already has options " +
			"`options` does not list, because the plan would not show their deletion: import the resource first " +
			"to manage such a context. " +
			"To retire an option and keep it on those issues, set `disabled = true` instead. A cascading select's " +
			"second-level options are not managed, but deleting a first-level option also deletes its " +
			"second-level options, because Jira requires that. Destroying this resource deletes every listed " +
			"option. To keep the options of a context Terraform no longer manages, use a `removed` block with " +
			"`destroy = false`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The identifier of the resource, in the format `{field_id}/{context_id}`.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					customFieldContextOptionsIDModifier{},
				},
			},
			"field_id": schema.StringAttribute{
				Description: "The ID of the custom field, for example `customfield_10100`. Changing it, or " +
					"`context_id`, deletes the listed options from the old context, then puts `options` on the new " +
					"one.",
				Required: true,
			},
			"context_id": schema.StringAttribute{
				Description: "The ID of the context, for example from `atlassian_jira_custom_field_context`.",
				Required:    true,
			},
			"options": schema.ListNestedAttribute{
				Description: "The options, in display order. Each value must be unique.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"value": schema.StringAttribute{
							Description: "The text of the option.",
							Required:    true,
							Validators: []validator.String{
								stringvalidator.LengthBetween(1, 255),
							},
						},
						"disabled": schema.BoolAttribute{
							Description: "Whether the option is disabled. A disabled option stays on the issues " +
								"that have it, but cannot be picked again. Defaults to false.",
							Optional: true,
							Computed: true,
							Default:  booldefault.StaticBool(false),
						},
					},
				},
			},
			"option_ids": schema.MapAttribute{
				Description: "The ID of each option, keyed by its value.",
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Map{
					customFieldContextOptionIDsModifier{},
				},
			},
		},
	}
}

func (r *customFieldContextOptionsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var options types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("options"), &options)...)
	if resp.Diagnostics.HasError() || options.IsNull() || options.IsUnknown() {
		return
	}

	var elements []customFieldContextOptionModel
	resp.Diagnostics.Append(options.ElementsAs(ctx, &elements, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	seen := make(map[string]bool, len(elements))
	for i, o := range elements {
		if o.Value.IsNull() || o.Value.IsUnknown() {
			continue
		}
		value := o.Value.ValueString()
		if seen[value] {
			resp.Diagnostics.AddAttributeError(
				path.Root("options").AtListIndex(i).AtName("value"),
				"Duplicate option value",
				fmt.Sprintf("The value %q is listed more than once. Each option of a context needs its own value.", value),
			)
		}
		seen[value] = true
	}
}

func (r *customFieldContextOptionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *customFieldContextOptionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan customFieldContextOptionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.refuseUnlistedOptions(ctx, plan, &resp.Diagnostics) {
		return
	}

	// Save state only when the apply succeeded. A Create that fails with state saved
	// leaves the resource tainted, and the next apply destroys it first, which deletes
	// the options. Without state, the next apply runs Create again, and Create
	// reconciles the context.
	if r.apply(ctx, &plan, &resp.Diagnostics) && !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *customFieldContextOptionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state customFieldContextOptionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	fieldID := state.FieldID.ValueString()
	contextID := state.ContextID.ValueString()

	current, found, err := readCustomFieldContextOptions(ctx, r.client, fieldID, contextID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field options", err.Error())
		return
	}
	if !found {
		// The field or the context was deleted out-of-band.
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(customFieldContextID(fieldID, contextID))
	state.Options, state.OptionIDs = customFieldContextOptionsState(current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *customFieldContextOptionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state customFieldContextOptionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Another field or context: do what a replacement would, and delete the listed
	// options from the old context first. If a later step fails, the prior state stays,
	// and the next refresh shows what is left on the old context. The plan shows nothing
	// of the new context, so it gets the same check as Create, before anything changes.
	if !plan.FieldID.Equal(state.FieldID) || !plan.ContextID.Equal(state.ContextID) {
		if !r.refuseUnlistedOptions(ctx, plan, &resp.Diagnostics) {
			return
		}
		if !r.deleteOptions(ctx, state, &resp.Diagnostics) {
			return
		}
	}

	// Save Jira's options even when they do not match. An Update error does not taint
	// the resource, and the next plan shows the difference.
	if r.apply(ctx, &plan, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *customFieldContextOptionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state customFieldContextOptionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.deleteOptions(ctx, state, &resp.Diagnostics)
}

func (r *customFieldContextOptionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	fieldID, contextID, ok := splitCustomFieldContextID(req.ID)
	if !ok {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected import ID in the format {field_id}/{context_id}, got %q", req.ID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("field_id"), fieldID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("context_id"), contextID)...)
}

// refuseUnlistedOptions reports an error, and returns false, when the planned context
// already holds options that plan does not list. Managing it would delete them, and
// the plan would not show that, because it shows no prior options. Importing the
// options first puts them in the state, so the plan shows the deletions. A missing
// context passes: apply reports it.
func (r *customFieldContextOptionsResource) refuseUnlistedOptions(ctx context.Context, plan customFieldContextOptionsResourceModel, diags *diag.Diagnostics) bool {
	listed := optionValues(ctx, plan.Options, diags)
	if diags.HasError() {
		return false
	}

	fieldID := plan.FieldID.ValueString()
	contextID := plan.ContextID.ValueString()
	current, _, err := readCustomFieldContextOptions(ctx, r.client, fieldID, contextID)
	if err != nil {
		diags.AddError("Error reading custom field options", err.Error())
		return false
	}

	var unlisted []string
	for _, o := range current {
		if !slices.Contains(listed, o.Value) {
			unlisted = append(unlisted, o.Value)
		}
	}
	if len(unlisted) == 0 {
		return true
	}
	diags.AddAttributeError(
		path.Root("options"),
		"Context has options the configuration does not list",
		fmt.Sprintf("Context %s of field %s already has the options %q, which `options` does not list. "+
			"Managing the context would delete them, and deleting an option removes it from every issue that has "+
			"it selected, but the plan does not show that. Add them to `options`, or import the resource first "+
			"with the ID %q, so the plan shows the deletions.",
			contextID, fieldID, unlisted, customFieldContextID(fieldID, contextID)),
	)
	return false
}

// deleteOptions deletes the options listed in model from its context, and reports
// whether it deleted them all. Options on the context that model does not list stay.
func (r *customFieldContextOptionsResource) deleteOptions(ctx context.Context, model customFieldContextOptionsResourceModel, diags *diag.Diagnostics) bool {
	listed := optionValues(ctx, model.Options, diags)
	if diags.HasError() {
		return false
	}

	fieldID := model.FieldID.ValueString()
	contextID := model.ContextID.ValueString()

	current, children, found, err := readCustomFieldContextOptionTree(ctx, r.client, fieldID, contextID)
	if err != nil {
		diags.AddError("Error reading custom field options", err.Error())
		return false
	}
	if !found {
		// The field or the context is already gone, and its options with it.
		return true
	}

	for _, o := range current {
		if !slices.Contains(listed, o.Value) {
			continue
		}
		if !r.deleteOption(ctx, fieldID, contextID, o, children[o.ID], diags) {
			return false
		}
	}
	return true
}

// deleteOption deletes a first-level option. Jira refuses to delete an option that still
// has second-level options, so it deletes those first. A 404 means an option is already
// gone.
func (r *customFieldContextOptionsResource) deleteOption(ctx context.Context, fieldID, contextID string, option customFieldContextOptionAPIResponse, children []string, diags *diag.Diagnostics) bool {
	optionsPath := customFieldContextOptionsPath(fieldID, contextID)
	for _, childID := range children {
		if _, err := r.client.DeleteWithStatus(ctx, optionsPath+"/"+atlassian.PathEscape(childID)); err != nil {
			diags.AddError(
				"Error deleting custom field option",
				fmt.Sprintf("Deleting second-level option %s of option %q (%s) of field %s context %s: %s",
					childID, option.Value, option.ID, fieldID, contextID, err),
			)
			return false
		}
	}
	if _, err := r.client.DeleteWithStatus(ctx, optionsPath+"/"+atlassian.PathEscape(option.ID)); err != nil {
		diags.AddError(
			"Error deleting custom field option",
			fmt.Sprintf("Deleting option %q (%s) of field %s context %s: %s", option.Value, option.ID, fieldID, contextID, err),
		)
		return false
	}
	return true
}

// apply makes the context hold exactly the planned options in the planned order, then
// writes what Jira reports into plan. It deletes the options that are not planned, sets
// `disabled` on the ones that differ, adds the missing ones, then moves all of them into
// order. Jira takes at most 1,000 options per request, so each step sends them in batches
// of that size. It returns true when plan holds the options Jira reports, which is also
// the case when they do not match the configuration and diags holds that error. The
// caller decides whether to save plan as state.
func (r *customFieldContextOptionsResource) apply(ctx context.Context, plan *customFieldContextOptionsResourceModel, diags *diag.Diagnostics) bool {
	var desired []customFieldContextOptionModel
	diags.Append(plan.Options.ElementsAs(ctx, &desired, false)...)
	if diags.HasError() {
		return false
	}

	fieldID := plan.FieldID.ValueString()
	contextID := plan.ContextID.ValueString()
	optionsPath := customFieldContextOptionsPath(fieldID, contextID)

	current, children, ok := r.readForApply(ctx, fieldID, contextID, diags)
	if !ok {
		return false
	}

	wanted := make(map[string]customFieldContextOptionModel, len(desired))
	for _, o := range desired {
		wanted[o.Value.ValueString()] = o
	}

	existing := make(map[string]bool, len(current))
	var updates []customFieldContextOptionWrite
	for _, o := range current {
		want, keep := wanted[o.Value]
		if !keep {
			if !r.deleteOption(ctx, fieldID, contextID, o, children[o.ID], diags) {
				return false
			}
			continue
		}
		existing[o.Value] = true
		if want.Disabled.ValueBool() != o.Disabled {
			updates = append(updates, customFieldContextOptionWrite{
				ID:       o.ID,
				Value:    o.Value,
				Disabled: want.Disabled.ValueBool(),
			})
		}
	}

	for batch := range slices.Chunk(updates, customFieldContextOptionsBatch) {
		if err := r.client.Put(ctx, optionsPath, customFieldContextOptionsWriteRequest{Options: batch}, nil); err != nil {
			diags.AddError(
				"Error updating custom field options",
				fmt.Sprintf("Updating options of field %s context %s: %s", fieldID, contextID, err),
			)
			return false
		}
	}

	var additions []customFieldContextOptionWrite
	for _, o := range desired {
		if existing[o.Value.ValueString()] {
			continue
		}
		additions = append(additions, customFieldContextOptionWrite{
			Value:    o.Value.ValueString(),
			Disabled: o.Disabled.ValueBool(),
		})
	}
	for batch := range slices.Chunk(additions, customFieldContextOptionsBatch) {
		if err := r.client.Post(ctx, optionsPath, customFieldContextOptionsWriteRequest{Options: batch}, nil); err != nil {
			diags.AddError(
				"Error adding custom field options",
				fmt.Sprintf("Adding options to field %s context %s: %s", fieldID, contextID, err),
			)
			return false
		}
	}

	desiredValues := make([]string, 0, len(desired))
	for _, o := range desired {
		desiredValues = append(desiredValues, o.Value.ValueString())
	}

	current, _, ok = r.readForApply(ctx, fieldID, contextID, diags)
	if !ok {
		return false
	}

	// Move only when the context holds exactly the configured options. If someone else
	// changed it in the meantime, send nothing: the check below reports it.
	currentValues := make([]string, 0, len(current))
	ids := make(map[string]string, len(current))
	for _, o := range current {
		currentValues = append(currentValues, o.Value)
		ids[o.Value] = o.ID
	}
	if !slices.Equal(currentValues, desiredValues) && sameFields(currentValues, desiredValues) && len(desiredValues) > 0 {
		order := make([]string, 0, len(desiredValues))
		for _, value := range desiredValues {
			order = append(order, ids[value])
		}
		// The first batch goes to the top, and each later batch right after the one before.
		body := customFieldContextOptionsMoveRequest{Position: "First"}
		for batch := range slices.Chunk(order, customFieldContextOptionsBatch) {
			body.CustomFieldOptionIDs = batch
			if err := r.client.Put(ctx, optionsPath+"/move", body, nil); err != nil {
				diags.AddError(
					"Error moving custom field options",
					fmt.Sprintf("Ordering options of field %s context %s: %s", fieldID, contextID, err),
				)
				return false
			}
			body = customFieldContextOptionsMoveRequest{After: batch[len(batch)-1]}
		}

		current, _, ok = r.readForApply(ctx, fieldID, contextID, diags)
		if !ok {
			return false
		}
	}

	plan.ID = types.StringValue(customFieldContextID(fieldID, contextID))
	plan.Options, plan.OptionIDs = customFieldContextOptionsState(current)

	if !customFieldContextOptionsMatch(current, desired) {
		diags.AddError(
			"Custom field options do not match the configuration",
			fmt.Sprintf("After the changes, Jira lists the options of field %s context %s as %s, but the configuration lists %s.",
				fieldID, contextID, describeOptions(current), describeDesiredOptions(desired)),
		)
	}
	return true
}

// readForApply reads the context's options and the IDs of their second-level options,
// and reports a missing context as an error.
func (r *customFieldContextOptionsResource) readForApply(ctx context.Context, fieldID, contextID string, diags *diag.Diagnostics) ([]customFieldContextOptionAPIResponse, map[string][]string, bool) {
	current, children, found, err := readCustomFieldContextOptionTree(ctx, r.client, fieldID, contextID)
	if err != nil {
		diags.AddError("Error reading custom field options", err.Error())
		return nil, nil, false
	}
	if !found {
		diags.AddError(
			"Custom field context not found",
			fmt.Sprintf("Jira found no context %s on field %s.", contextID, fieldID),
		)
		return nil, nil, false
	}
	return current, children, true
}

// customFieldContextOptionsState converts Jira's options to the `options` and
// `option_ids` attributes.
func customFieldContextOptionsState(options []customFieldContextOptionAPIResponse) (types.List, types.Map) {
	objectType := types.ObjectType{AttrTypes: customFieldContextOptionAttrTypes}
	elements := make([]attr.Value, 0, len(options))
	ids := make(map[string]attr.Value, len(options))
	for _, o := range options {
		elements = append(elements, types.ObjectValueMust(customFieldContextOptionAttrTypes, map[string]attr.Value{
			"value":    types.StringValue(o.Value),
			"disabled": types.BoolValue(o.Disabled),
		}))
		ids[o.Value] = types.StringValue(o.ID)
	}
	return types.ListValueMust(objectType, elements), types.MapValueMust(types.StringType, ids)
}

// customFieldContextOptionsMatch reports whether Jira's options are the desired ones,
// in the same order and with the same disabled flags.
func customFieldContextOptionsMatch(current []customFieldContextOptionAPIResponse, desired []customFieldContextOptionModel) bool {
	if len(current) != len(desired) {
		return false
	}
	for i, o := range current {
		if o.Value != desired[i].Value.ValueString() || o.Disabled != desired[i].Disabled.ValueBool() {
			return false
		}
	}
	return true
}

func describeOptions(options []customFieldContextOptionAPIResponse) string {
	values := make([]string, 0, len(options))
	for _, o := range options {
		values = append(values, describeOption(o.Value, o.Disabled))
	}
	return fmt.Sprintf("%q", values)
}

func describeDesiredOptions(options []customFieldContextOptionModel) string {
	values := make([]string, 0, len(options))
	for _, o := range options {
		values = append(values, describeOption(o.Value.ValueString(), o.Disabled.ValueBool()))
	}
	return fmt.Sprintf("%q", values)
}

func describeOption(value string, disabled bool) string {
	if disabled {
		return value + " (disabled)"
	}
	return value
}

// optionValues returns the values listed in an `options` attribute.
func optionValues(ctx context.Context, options types.List, diags *diag.Diagnostics) []string {
	if options.IsNull() || options.IsUnknown() {
		return nil
	}
	var elements []customFieldContextOptionModel
	diags.Append(options.ElementsAs(ctx, &elements, false)...)
	values := make([]string, 0, len(elements))
	for _, o := range elements {
		values = append(values, o.Value.ValueString())
	}
	return values
}

// customFieldContextOptionsIDModifier plans id as {field_id}/{context_id}, known once
// both are. Keeping the prior id instead would fail the apply when the context changes,
// because the id Update writes would not match the plan.
type customFieldContextOptionsIDModifier struct{}

func (m customFieldContextOptionsIDModifier) Description(_ context.Context) string {
	return "The value is `{field_id}/{context_id}`, known once both are."
}

func (m customFieldContextOptionsIDModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m customFieldContextOptionsIDModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// The resource is being destroyed.
	if req.Plan.Raw.IsNull() {
		return
	}

	var fieldID, contextID types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("field_id"), &fieldID)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("context_id"), &contextID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if fieldID.IsNull() || fieldID.IsUnknown() || contextID.IsNull() || contextID.IsUnknown() {
		return
	}

	resp.PlanValue = types.StringValue(customFieldContextID(fieldID.ValueString(), contextID.ValueString()))
}

// customFieldContextOptionIDsModifier plans option_ids from the prior state when the
// field, the context and the set of values stay the same, so a reorder or a new
// disabled flag does not show every ID as unknown. Otherwise the IDs stay unknown
// until the apply.
type customFieldContextOptionIDsModifier struct{}

func (m customFieldContextOptionIDsModifier) Description(_ context.Context) string {
	return "Keeps the prior IDs while the options keep the same values."
}

func (m customFieldContextOptionIDsModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m customFieldContextOptionIDsModifier) PlanModifyMap(ctx context.Context, req planmodifier.MapRequest, resp *planmodifier.MapResponse) {
	// Creating or destroying the resource, or the configuration has a value.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}

	var plan, state customFieldContextOptionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.FieldID.Equal(state.FieldID) || !plan.ContextID.Equal(state.ContextID) ||
		plan.Options.IsUnknown() || state.OptionIDs.IsNull() || state.OptionIDs.IsUnknown() {
		resp.PlanValue = types.MapUnknown(types.StringType)
		return
	}

	planned := optionValues(ctx, plan.Options, &resp.Diagnostics)
	var known map[string]string
	resp.Diagnostics.Append(state.OptionIDs.ElementsAs(ctx, &known, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(planned) != len(known) {
		resp.PlanValue = types.MapUnknown(types.StringType)
		return
	}
	for _, value := range planned {
		if _, ok := known[value]; !ok {
			resp.PlanValue = types.MapUnknown(types.StringType)
			return
		}
	}

	resp.PlanValue = state.OptionIDs
}
