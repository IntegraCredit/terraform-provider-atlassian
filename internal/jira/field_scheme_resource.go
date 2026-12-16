package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &fieldSchemeResource{}
	_ resource.ResourceWithImportState    = &fieldSchemeResource{}
	_ resource.ResourceWithValidateConfig = &fieldSchemeResource{}
)

// The renderer types Jira offers for text fields.
var fieldRendererTypes = []string{"jira-text-renderer", "atlassian-wiki-renderer"}

var fieldSchemeOverrideAttrTypes = map[string]attr.Type{
	"required":      types.BoolType,
	"description":   types.StringType,
	"renderer_type": types.StringType,
}

var fieldSchemeFieldAttrTypes = map[string]attr.Type{
	"available_on":        types.SetType{ElemType: types.StringType},
	"required":            types.BoolType,
	"description":         types.StringType,
	"renderer_type":       types.StringType,
	"work_type_overrides": types.MapType{ElemType: types.ObjectType{AttrTypes: fieldSchemeOverrideAttrTypes}},
}

// NewFieldSchemeResource returns a new field scheme resource.
func NewFieldSchemeResource() resource.Resource {
	return &fieldSchemeResource{}
}

type fieldSchemeResource struct {
	client *atlassian.Client
}

type fieldSchemeResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Fields      types.Map    `tfsdk:"fields"`
}

type fieldSchemeFieldModel struct {
	AvailableOn       types.Set    `tfsdk:"available_on"`
	Required          types.Bool   `tfsdk:"required"`
	Description       types.String `tfsdk:"description"`
	RendererType      types.String `tfsdk:"renderer_type"`
	WorkTypeOverrides types.Map    `tfsdk:"work_type_overrides"`
}

type fieldSchemeOverrideModel struct {
	Required     types.Bool   `tfsdk:"required"`
	Description  types.String `tfsdk:"description"`
	RendererType types.String `tfsdk:"renderer_type"`
}

func (r *fieldSchemeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_field_scheme"
}

func (r *fieldSchemeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud field scheme: the fields a project's work items have, the work types " +
			"each field is available on, and whether it is required. Field schemes replace field configurations " +
			"and field configuration schemes, and Jira marks their REST API as experimental. `fields` lists every " +
			"field of the scheme: applying the resource removes any other field, except the fields Jira keeps in " +
			"every field scheme (such as Summary, Issue Type and fields that apps manage). Jira does not let those " +
			"be removed or limited to some work types. List one of them only to manage the settings Jira lets you " +
			"change. When one leaves `fields`, it stays in the scheme with its last settings, so to change them " +
			"back, set them in `fields` and apply before removing the entry. Jira fills a new scheme with fields " +
			"it picks: the ones it keeps in every scheme and some it lets you remove, such as Reporter, Labels and " +
			"Description. Creating the resource removes the removable ones that `fields` does not list, and the " +
			"create plan does not show those removals. An import reads every field, the ones Jira keeps included. " +
			"A configuration that lists them all plans no change after the import. One that leaves them out shows " +
			"them leaving `fields` in the first plan, and that apply changes nothing in Jira. Assign the scheme to " +
			"a project with `atlassian_jira_project_field_scheme`. Jira refuses to delete a scheme that a project uses.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the field scheme.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the field scheme. Jira requires it to be unique.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"description": schema.StringAttribute{
				Description: "The description of the field scheme.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"fields": schema.MapNestedAttribute{
				Description: "The fields of the scheme, keyed by field ID, for example `summary` or " +
					"`customfield_10100`. The settings of each field apply to every work type it is available on, " +
					"except where `work_type_overrides` sets something else for a work type.",
				Required: true,
				Validators: []validator.Map{
					mapvalidator.KeysAre(stringvalidator.LengthAtLeast(1)),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"available_on": schema.SetAttribute{
							Description: "The IDs of the work types (issue types) the field is available on. " +
								"Leave it out for every work type.",
							Optional:    true,
							ElementType: types.StringType,
							Validators: []validator.Set{
								setvalidator.SizeAtLeast(1),
								setvalidator.ValueStringsAre(stringvalidator.RegexMatches(numericIDPattern,
									"must be a work type ID")),
							},
						},
						"required": schema.BoolAttribute{
							Description: "Whether the field is required on every work type it is available on. " +
								"Defaults to `false`. To require it on some work types only, set `required` in " +
								"`work_type_overrides` for those work types.",
							Optional: true,
							Computed: true,
							PlanModifiers: []planmodifier.Bool{
								fieldDefaultBool{},
							},
						},
						"description": schema.StringAttribute{
							Description: "The description shown with the field. Defaults to none.",
							Optional:    true,
							Computed:    true,
							PlanModifiers: []planmodifier.String{
								fieldDefaultString{},
							},
						},
						"renderer_type": schema.StringAttribute{
							Description: "How a text field is shown: `jira-text-renderer` (plain text) or " +
								"`atlassian-wiki-renderer` (rich text). Jira lets only some text fields change it. " +
								"Leave it out to keep the one Jira gives the field.",
							Optional: true,
							Computed: true,
							PlanModifiers: []planmodifier.String{
								keepPriorRendererType{},
							},
							Validators: []validator.String{
								stringvalidator.OneOf(fieldRendererTypes...),
							},
						},
						"work_type_overrides": schema.MapNestedAttribute{
							Description: "Settings for single work types, keyed by work type ID. A setting left " +
								"out takes the field's own. For a field limited by `available_on`, only those " +
								"work types may be listed.",
							Optional: true,
							Validators: []validator.Map{
								mapvalidator.KeysAre(stringvalidator.RegexMatches(numericIDPattern,
									"must be a work type ID")),
							},
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"required": schema.BoolAttribute{
										Description: "Whether the field is required on the work type.",
										Optional:    true,
									},
									"description": schema.StringAttribute{
										Description: "The description shown with the field on the work type.",
										Optional:    true,
									},
									"renderer_type": schema.StringAttribute{
										Description: "How the text field is shown on the work type: " +
											"`jira-text-renderer` or `atlassian-wiki-renderer`.",
										Optional: true,
										Validators: []validator.String{
											stringvalidator.OneOf(fieldRendererTypes...),
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

// fieldDefaultBool and fieldDefaultString plan false and "" for a field setting
// left out of the configuration. A schema Default would do the same, but the
// framework also applies it inside a field whose whole object is unknown, such as
// one taken from a module output, and Terraform then rejects the plan. These leave
// the setting unknown until the object is known.
type fieldDefaultBool struct{}

func (m fieldDefaultBool) Description(_ context.Context) string {
	return "Defaults to false when the field object is known."
}

func (m fieldDefaultBool) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m fieldDefaultBool) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if req.ConfigValue.IsNull() && fieldObjectKnown(ctx, req.Config, req.Path) {
		resp.PlanValue = types.BoolValue(false)
	}
}

type fieldDefaultString struct{}

func (m fieldDefaultString) Description(_ context.Context) string {
	return "Defaults to an empty string when the field object is known."
}

func (m fieldDefaultString) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m fieldDefaultString) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.ConfigValue.IsNull() && fieldObjectKnown(ctx, req.Config, req.Path) {
		resp.PlanValue = types.StringValue("")
	}
}

// fieldObjectKnown reports whether the configuration knows the object that holds
// the attribute at p.
func fieldObjectKnown(ctx context.Context, config tfsdk.Config, p path.Path) bool {
	var parent types.Object
	if diags := config.GetAttribute(ctx, p.ParentPath(), &parent); diags.HasError() {
		return false
	}
	return !parent.IsUnknown() && !parent.IsNull()
}

// knownObjects decodes the known objects of a map of objects, keyed as in the map.
// It skips entries that are null or unknown.
func knownObjects[T any](ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]T {
	result := map[string]T{}
	for key, v := range m.Elements() {
		obj, ok := v.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}
		var model T
		diags.Append(obj.As(ctx, &model, basetypes.ObjectAsOptions{})...)
		if diags.HasError() {
			return nil
		}
		result[key] = model
	}
	return result
}

// keepPriorRendererType plans the renderer type a field had before when the
// configuration leaves it out. Unlike UseStateForUnknown, it leaves a field that is
// new to the map unknown, because that field has no prior value to keep.
type keepPriorRendererType struct{}

func (m keepPriorRendererType) Description(_ context.Context) string {
	return "Keeps the prior renderer type of a field that already had one."
}

func (m keepPriorRendererType) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m keepPriorRendererType) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}
	resp.PlanValue = req.StateValue
}

func (r *fieldSchemeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig checks what Jira would refuse or silently ignore: an override for
// a work type the field is not available on, and an override that sets nothing.
func (r *fieldSchemeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fieldSchemeResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Fields.IsNull() || config.Fields.IsUnknown() {
		return
	}

	// A known map can hold an unknown field or override, such as one taken from a
	// module output. Check only the entries that are known.
	fields := knownObjects[fieldSchemeFieldModel](ctx, config.Fields, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, fieldID := range sortedKeys(fields) {
		f := fields[fieldID]
		if f.WorkTypeOverrides.IsNull() || f.WorkTypeOverrides.IsUnknown() {
			continue
		}
		overrides := knownObjects[fieldSchemeOverrideModel](ctx, f.WorkTypeOverrides, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}

		// Check overrides against available_on only once every work type in it is known.
		var availableOn []string
		limited := !f.AvailableOn.IsNull() && !f.AvailableOn.IsUnknown()
		if limited {
			for _, v := range f.AvailableOn.Elements() {
				s, ok := v.(types.String)
				if !ok || s.IsUnknown() {
					limited = false
					break
				}
				availableOn = append(availableOn, s.ValueString())
			}
		}

		for _, workType := range sortedKeys(overrides) {
			o := overrides[workType]
			attrPath := path.Root("fields").AtMapKey(fieldID).AtName("work_type_overrides").AtMapKey(workType)
			if o.Required.IsNull() && o.Description.IsNull() && o.RendererType.IsNull() {
				resp.Diagnostics.AddAttributeError(attrPath, "Empty work type override",
					fmt.Sprintf("The override of field %s for work type %s sets nothing. Set required, "+
						"description or renderer_type, or remove it.", fieldID, workType))
			}
			if limited && !slices.Contains(availableOn, workType) {
				resp.Diagnostics.AddAttributeError(attrPath, "Override for a work type the field is not on",
					fmt.Sprintf("Field %s is not available on work type %s, so Jira would ignore its override. "+
						"Add the work type to available_on or remove the override.", fieldID, workType))
			}
		}
	}
}

func (r *fieldSchemeResource) api() fieldSchemeAPI {
	return fieldSchemeAPI{client: r.client}
}

func (r *fieldSchemeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fieldSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	desired := schemeFieldsFromModel(ctx, plan.Fields, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	body := fieldSchemeWriteRequest{Name: plan.Name.ValueString(), Description: plan.Description.ValueString()}
	var created fieldSchemeAPIScheme
	if err := r.client.Post(ctx, fieldSchemesPath, body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating field scheme", err.Error())
		return
	}
	if created.ID == "" {
		resp.Diagnostics.AddError("Error creating field scheme", "Jira returned no ID for the new field scheme.")
		return
	}
	plan.ID = types.StringValue(created.ID.String())

	r.applyAndRead(ctx, &plan, desired, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *fieldSchemeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fieldSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	desired := schemeFieldsFromModel(ctx, plan.Fields, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.ID = state.ID
	if !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		body := fieldSchemeWriteRequest{Name: plan.Name.ValueString(), Description: plan.Description.ValueString()}
		if err := r.client.Put(ctx, fieldSchemePath(state.ID.ValueString()), body, nil); err != nil {
			resp.Diagnostics.AddError("Error updating field scheme", err.Error())
			return
		}
	}

	r.applyAndRead(ctx, &plan, desired, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// applyAndRead applies the planned fields to the scheme and reads them back into
// the model. When the apply fails or Jira stores something other than planned, it
// adds an error and leaves Jira's fields in the model, so that the state records
// what Jira has.
func (r *fieldSchemeResource) applyAndRead(ctx context.Context, model *fieldSchemeResourceModel, desired map[string]schemeField, diags *diag.Diagnostics) {
	schemeID := model.ID.ValueString()
	applyErr := r.api().applyFields(ctx, schemeID, desired)

	current, err := r.api().fields(ctx, schemeID)
	if err != nil || current == nil {
		if applyErr != nil {
			diags.AddError("Error changing the fields of the field scheme", applyErr.Error())
		}
		if err == nil {
			err = fmt.Errorf("field scheme %s not found", schemeID)
		}
		diags.AddError("Error reading the fields of the field scheme", err.Error())
		// Record the plan, without the renderer types only Jira could fill in, so
		// that the state holds no unknown value. The next read corrects the rest.
		model.Fields = schemeFieldsToModel(desired, diags)
		return
	}

	fields, mismatched := schemeStateFields(desired, current, false)
	for id := range fields {
		if _, ok := desired[id]; !ok {
			mismatched = append(mismatched, id)
		}
	}
	model.Fields = schemeFieldsToModel(fields, diags)

	if applyErr != nil {
		diags.AddError("Error changing the fields of the field scheme", applyErr.Error())
		return
	}
	if len(mismatched) > 0 {
		slices.Sort(mismatched)
		diags.AddError("Field scheme differs from the plan",
			fmt.Sprintf("After the apply, Jira stores these fields of field scheme %s differently from the "+
				"plan: %s. The state records what Jira stores; the next plan shows the difference.",
				schemeID, strings.Join(slices.Compact(mismatched), ", ")))
	}
}

func (r *fieldSchemeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fieldSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	schemeID := state.ID.ValueString()
	scheme, err := r.api().get(ctx, schemeID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading field scheme", err.Error())
		return
	}
	if scheme == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	current, err := r.api().fields(ctx, schemeID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the fields of the field scheme", err.Error())
		return
	}
	if current == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	// Only an import leaves fields null: Create and Update always set them. An
	// import reads every field, including the ones Jira keeps in every scheme.
	importing := state.Fields.IsNull()
	var prior map[string]schemeField
	if !importing {
		prior = schemeFieldsFromModel(ctx, state.Fields, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	fields, _ := schemeStateFields(prior, current, importing)

	state.Name = types.StringValue(scheme.Name)
	state.Description = types.StringValue(scheme.Description)
	state.Fields = schemeFieldsToModel(fields, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *fieldSchemeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fieldSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	status, err := r.client.DeleteWithStatus(ctx, fieldSchemePath(state.ID.ValueString()))
	if status == http.StatusNotFound {
		return
	}
	if err != nil {
		detail := err.Error()
		if status == http.StatusConflict {
			detail += "\n\nJira does not delete a field scheme that a project uses. Assign those projects " +
				"another field scheme first."
		}
		resp.Diagnostics.AddError("Error deleting field scheme", detail)
	}
}

func (r *fieldSchemeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !numericIDPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the numeric ID of a field scheme, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// schemeStateFields builds the fields to record from Jira's. A field the prior state or
// plan has keeps its form there when it gives every work type the same settings
// as Jira; otherwise it takes Jira's in canonical form, and is reported as
// mismatched. A field the prior state lacks is recorded unless Jira keeps it in
// every scheme, or, outside an import, unless it is one Jira lets nobody remove.
// Fields of the prior state that Jira lacks are reported as mismatched.
func schemeStateFields(prior map[string]schemeField, current map[string]jiraSchemeField, importing bool) (map[string]schemeField, []string) {
	fields := map[string]schemeField{}
	var mismatched []string
	for _, id := range sortedKeys(current) {
		j := current[id]
		p, ok := prior[id]
		if !ok {
			if j.Hidden || (j.Locked && !importing) {
				continue
			}
			fields[id] = j.canonical()
			continue
		}
		if resolved, same := resolve(p, j); same {
			fields[id] = resolved
		} else {
			fields[id] = j.canonical()
			mismatched = append(mismatched, id)
		}
	}
	for _, id := range sortedKeys(prior) {
		if _, ok := current[id]; !ok {
			mismatched = append(mismatched, id)
		}
	}
	return fields, mismatched
}

// schemeFieldsFromModel converts the fields of a plan or state.
func schemeFieldsFromModel(ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]schemeField {
	fields := map[string]schemeField{}
	if m.IsNull() || m.IsUnknown() {
		return fields
	}
	var models map[string]fieldSchemeFieldModel
	diags.Append(m.ElementsAs(ctx, &models, false)...)
	if diags.HasError() {
		return nil
	}

	for id, fm := range models {
		f := schemeField{
			Values: fieldValues{
				Required:     fm.Required.ValueBool(),
				Description:  fm.Description.ValueString(),
				RendererType: fm.RendererType.ValueString(),
			},
			RendererUnknown: fm.RendererType.IsUnknown() || fm.RendererType.IsNull(),
		}
		if !fm.AvailableOn.IsNull() && !fm.AvailableOn.IsUnknown() {
			f.AvailableOn = setStrings(ctx, fm.AvailableOn, diags)
			sortWorkTypes(f.AvailableOn)
		}
		if !fm.WorkTypeOverrides.IsNull() && !fm.WorkTypeOverrides.IsUnknown() {
			var overrides map[string]fieldSchemeOverrideModel
			diags.Append(fm.WorkTypeOverrides.ElementsAs(ctx, &overrides, false)...)
			f.Overrides = map[string]fieldOverride{}
			for workType, om := range overrides {
				f.Overrides[workType] = fieldOverride{
					Required:     om.Required.ValueBoolPointer(),
					Description:  om.Description.ValueStringPointer(),
					RendererType: om.RendererType.ValueStringPointer(),
				}
			}
		}
		fields[id] = f
	}
	return fields
}

// schemeFieldsToModel converts fields for a state. A field with no overrides gets
// a null work_type_overrides.
func schemeFieldsToModel(fields map[string]schemeField, diags *diag.Diagnostics) types.Map {
	elements := make(map[string]attr.Value, len(fields))
	for id, f := range fields {
		availableOn := types.SetNull(types.StringType)
		if f.AvailableOn != nil {
			values := make([]attr.Value, len(f.AvailableOn))
			for i, t := range f.AvailableOn {
				values[i] = types.StringValue(t)
			}
			availableOn = types.SetValueMust(types.StringType, values)
		}

		overrideType := types.ObjectType{AttrTypes: fieldSchemeOverrideAttrTypes}
		overrides := types.MapNull(overrideType)
		if f.Overrides != nil {
			values := make(map[string]attr.Value, len(f.Overrides))
			for workType, o := range f.Overrides {
				obj, d := types.ObjectValue(fieldSchemeOverrideAttrTypes, map[string]attr.Value{
					"required":      types.BoolPointerValue(o.Required),
					"description":   types.StringPointerValue(o.Description),
					"renderer_type": types.StringPointerValue(o.RendererType),
				})
				diags.Append(d...)
				values[workType] = obj
			}
			m, d := types.MapValue(overrideType, values)
			diags.Append(d...)
			overrides = m
		}

		// A renderer type the plan left to Jira and that was never read back stays
		// null; the next read fills it in.
		renderer := types.StringValue(f.Values.RendererType)
		if f.RendererUnknown {
			renderer = types.StringNull()
		}

		obj, d := types.ObjectValue(fieldSchemeFieldAttrTypes, map[string]attr.Value{
			"available_on":        availableOn,
			"required":            types.BoolValue(f.Values.Required),
			"description":         types.StringValue(f.Values.Description),
			"renderer_type":       renderer,
			"work_type_overrides": overrides,
		})
		diags.Append(d...)
		elements[id] = obj
	}

	m, d := types.MapValue(types.ObjectType{AttrTypes: fieldSchemeFieldAttrTypes}, elements)
	diags.Append(d...)
	return m
}
