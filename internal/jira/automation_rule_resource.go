package jira

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &automationRuleResource{}
	_ resource.ResourceWithImportState    = &automationRuleResource{}
	_ resource.ResourceWithValidateConfig = &automationRuleResource{}
)

// NewAutomationRuleResource returns a new Jira automation rule resource.
func NewAutomationRuleResource() resource.Resource {
	return &automationRuleResource{}
}

type automationRuleResource struct {
	client *atlassian.Client
}

type automationRuleResourceModel struct {
	ID          types.String       `tfsdk:"id"`
	Rule        automationRuleJSON `tfsdk:"rule"`
	Enabled     types.Bool         `tfsdk:"enabled"`
	Global      types.Bool         `tfsdk:"global"`
	ProjectIDs  types.Set          `tfsdk:"project_ids"`
	ProjectType types.String       `tfsdk:"project_type"`
}

func (r *automationRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_automation_rule"
}

func (r *automationRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud automation rule through Atlassian's automation rule API, which " +
			"Atlassian's API gateway serves (see the provider's api_gateway_url). The provider's user must be a " +
			"Jira administrator. The rule's trigger, conditions and actions are JSON in the shape of the API's " +
			"GET /rule/{ruleUuid} response, which Atlassian does not fully document: to find a component's JSON, " +
			"build the rule in Jira, import it and read its rule attribute. Jira cannot parse a rule without " +
			"name, actor, authorAccountId, canOtherRuleTrigger, notifyOnError, writeAccessType, a trigger and at " +
			"least one component. Jira stores its current schemaVersion for the trigger and each component, " +
			"whatever is sent, so leave schemaVersion out: the resource sends null where it is missing, and a " +
			"configured schemaVersion never shows as a change. The rule's JSON is stored in state and plans as it " +
			"is, including any secret a component holds, such as a web request header. Rules whose components " +
			"use connections to other products are not supported.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The UUID of the rule.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"rule": schema.StringAttribute{
				Description: "The rule as a JSON object, usually written with jsonencode: name, description, trigger, " +
					"components, actor, labels and the other keys of the API's rule payload. Leave out uuid, state " +
					"and ruleScopeARIs, which the resource sets from id, enabled and the scope attributes, and " +
					"created and updated, which only Jira sets. Keys that Jira adds, such as component IDs and " +
					"defaults, do not show as changes, and a key set to null, false, \"\", [] or {} matches a " +
					"missing one. A change to a key Jira added outside Terraform shows only if the configuration " +
					"sets that key. After an import, rule holds the rule as Jira returns it, and the first plan " +
					"shows any difference from the configuration as an update.",
				CustomType: automationRuleJSONType{},
				Required:   true,
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the rule runs. Defaults to true. A rule is disabled before it is deleted.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"global": schema.BoolAttribute{
				Description: "Set to true to run the rule in every project of the site. " +
					"Set exactly one of global = true, project_ids or project_type.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects the rule runs in.",
				ElementType: types.StringType,
				Optional:    true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(numericIDPattern, "must be a numeric project ID")),
				},
			},
			"project_type": schema.StringAttribute{
				Description: "The project type the rule runs in, in all its projects: jira-software, jira-core " +
					"(business projects), jira-servicedesk, jira-customer-service or jira-product-discovery.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(automationProjectTypePattern, "must be a project type such as jira-software"),
				},
			},
		},
	}
}

func (r *automationRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig checks that rule is a JSON object without the keys the
// resource sets, and that exactly one scope is set.
func (r *automationRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config automationRuleResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Rule.IsNull() && !config.Rule.IsUnknown() {
		rule, err := decodeAutomationRule(config.Rule.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("rule"), "Invalid automation rule", err.Error())
		} else {
			for _, problem := range checkAutomationRuleKeys(rule) {
				resp.Diagnostics.AddAttributeError(path.Root("rule"), "Invalid automation rule", problem)
			}
		}
	}

	if config.Global.IsUnknown() || config.ProjectIDs.IsUnknown() || config.ProjectType.IsUnknown() {
		return
	}
	scopes := 0
	if config.Global.ValueBool() {
		scopes++
	}
	if !config.ProjectIDs.IsNull() {
		scopes++
	}
	if !config.ProjectType.IsNull() {
		scopes++
	}
	if scopes != 1 {
		resp.Diagnostics.AddAttributeError(
			path.Root("global"),
			"Invalid automation rule scope",
			"Set exactly one of global = true, project_ids or project_type.",
		)
	}
}

func (r *automationRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan automationRuleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	automation, aris, diags := r.prepare(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	body, err := automationRuleWriteBody(plan, aris)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("rule"), "Invalid automation rule", err.Error())
		return
	}

	var created automationRuleUUIDResponse
	if err := automation.Post(ctx, "/rule", body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating automation rule", automationRuleParseHint(err).Error())
		return
	}
	if created.RuleUUID == "" {
		resp.Diagnostics.AddError("Error creating automation rule", "POST /rule returned no ruleUuid")
		return
	}

	plan.ID = types.StringValue(created.RuleUUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(r.checkStored(ctx, automation, plan, aris)...)
}

func (r *automationRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state automationRuleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	automation, err := r.client.Automation(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}
	cloudID, err := r.client.CloudID(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}

	rule, found, err := getAutomationRule(ctx, automation, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	model, diags := automationRuleModelFromAPI(ctx, state.ID.ValueString(), rule, cloudID)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *automationRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state automationRuleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	uuid := state.ID.ValueString()

	automation, aris, diags := r.prepare(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	cloudID, err := r.client.CloudID(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error updating automation rule", err.Error())
		return
	}
	stateScope, diags := automationRuleScopeFromModel(ctx, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	switch {
	case !plan.Rule.Equal(state.Rule):
		// A rule update sets the rule's state and scope too.
		body, err := automationRuleWriteBody(plan, aris)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("rule"), "Invalid automation rule", err.Error())
			return
		}
		if err := automation.Put(ctx, automationRulePath(uuid), body, nil); err != nil {
			resp.Diagnostics.AddError("Error updating automation rule", automationRuleParseHint(err).Error())
			return
		}

	default:
		if !slices.Equal(aris, stateScope.ARIs(cloudID)) {
			if err := setAutomationRuleScope(ctx, automation, uuid, aris); err != nil {
				resp.Diagnostics.AddError("Error updating automation rule scope", err.Error())
				return
			}
		}
		if !plan.Enabled.Equal(state.Enabled) {
			found, err := setAutomationRuleState(ctx, automation, uuid, plan.Enabled.ValueBool())
			if err == nil && !found {
				err = fmt.Errorf("rule %s does not exist", uuid)
			}
			if err != nil {
				resp.Diagnostics.AddError("Error updating automation rule state", err.Error())
				return
			}
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(r.checkStored(ctx, automation, plan, aris)...)
}

// Delete disables the rule, because Jira deletes only a disabled rule, then
// deletes it.
func (r *automationRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state automationRuleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	automation, err := r.client.Automation(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting automation rule", err.Error())
		return
	}

	if err := deleteAutomationRule(ctx, automation, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error deleting automation rule", err.Error())
	}
}

func (r *automationRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// prepare returns the automation client and the scope ARIs of plan.
func (r *automationRuleResource) prepare(ctx context.Context, plan automationRuleResourceModel) (*atlassian.Client, []string, diag.Diagnostics) {
	var diags diag.Diagnostics

	automation, err := r.client.Automation(ctx)
	if err != nil {
		diags.AddError("Error reaching the automation rule API", err.Error())
		return nil, nil, diags
	}
	cloudID, err := r.client.CloudID(ctx)
	if err != nil {
		diags.AddError("Error reaching the automation rule API", err.Error())
		return nil, nil, diags
	}

	scope, scopeDiags := automationRuleScopeFromModel(ctx, plan)
	diags.Append(scopeDiags...)
	if diags.HasError() {
		return nil, nil, diags
	}

	return automation, scope.ARIs(cloudID), diags
}

// checkStored reads the rule back after a write and warns when Jira stored
// something other than the plan, which the next plan would show as a change.
func (r *automationRuleResource) checkStored(ctx context.Context, automation *atlassian.Client, plan automationRuleResourceModel, aris []string) diag.Diagnostics {
	var diags diag.Diagnostics

	rule, found, err := getAutomationRule(ctx, automation, plan.ID.ValueString())
	if err != nil || !found {
		// The next refresh reads the rule again.
		return diags
	}

	want, err := decodeJSON(plan.Rule.ValueString())
	if err != nil {
		return diags
	}
	normalized, err := normalizeAutomationRule(rule)
	if err != nil {
		return diags
	}
	got, err := decodeJSON(normalized)
	if err != nil {
		return diags
	}
	if diff := automationRuleDifference(want, got); diff != "" {
		diags.AddAttributeWarning(
			path.Root("rule"),
			"Jira stored a different automation rule",
			fmt.Sprintf("Jira stored the rule differently from the configuration at %s, so the next plan will show "+
				"a change. Make the configuration match the rule as Jira returns it.", diff),
		)
	}

	if state, _ := rule["state"].(string); state != automationRuleState(plan.Enabled.ValueBool()) {
		diags.AddAttributeWarning(
			path.Root("enabled"),
			"Jira set another rule state",
			fmt.Sprintf("The rule is %s in Jira, not %s. Jira disables a rule whose connections the API "+
				"token's user does not own.", state, automationRuleState(plan.Enabled.ValueBool())),
		)
	}

	gotARIs := jsonStrings(rule["ruleScopeARIs"])
	slices.Sort(gotARIs)
	if !slices.Equal(gotARIs, aris) {
		diags.AddWarning(
			"Jira set another rule scope",
			fmt.Sprintf("The rule's scope in Jira is %v, not %v.", gotARIs, aris),
		)
	}

	return diags
}

// deleteAutomationRule disables a rule and deletes it. A rule that does not
// exist counts as deleted.
func deleteAutomationRule(ctx context.Context, automation *atlassian.Client, uuid string) error {
	found, err := setAutomationRuleState(ctx, automation, uuid, false)
	if err != nil {
		return fmt.Errorf("disabling the rule before deleting it: %w", err)
	}
	if !found {
		return nil
	}

	if _, err := automation.DeleteWithStatus(ctx, automationRulePath(uuid)); err != nil {
		return err
	}
	return nil
}

// automationRuleWriteBody returns the body of a rule create or update: the
// configured rule, with the state and scope of the resource's attributes, and
// a null schemaVersion where it has none.
func automationRuleWriteBody(plan automationRuleResourceModel, aris []string) (map[string]any, error) {
	rule, err := decodeAutomationRule(plan.Rule.ValueString())
	if err != nil {
		return nil, err
	}
	fillSchemaVersions(rule)
	rule["state"] = automationRuleState(plan.Enabled.ValueBool())
	rule["ruleScopeARIs"] = aris
	return map[string]any{"rule": rule}, nil
}

// automationRuleScopeFromModel returns the scope that a model's attributes set.
func automationRuleScopeFromModel(ctx context.Context, model automationRuleResourceModel) (automationRuleScope, diag.Diagnostics) {
	var diags diag.Diagnostics
	scope := automationRuleScope{Global: model.Global.ValueBool()}

	if !model.ProjectIDs.IsNull() && !model.ProjectIDs.IsUnknown() {
		diags.Append(model.ProjectIDs.ElementsAs(ctx, &scope.ProjectIDs, false)...)
	}
	scope.ProjectType = model.ProjectType.ValueString()
	return scope, diags
}

// automationRuleModelFromAPI returns the model of a rule the API returned.
func automationRuleModelFromAPI(ctx context.Context, uuid string, rule map[string]any, cloudID string) (automationRuleResourceModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	normalized, err := normalizeAutomationRule(rule)
	if err != nil {
		diags.AddError("Error reading automation rule", err.Error())
		return automationRuleResourceModel{}, diags
	}

	scope, err := parseAutomationRuleScope(jsonStrings(rule["ruleScopeARIs"]), cloudID)
	if err != nil {
		diags.AddError("Unsupported automation rule scope", err.Error())
		return automationRuleResourceModel{}, diags
	}

	state, _ := rule["state"].(string)
	model := automationRuleResourceModel{
		ID:          types.StringValue(uuid),
		Rule:        newAutomationRuleJSON(normalized),
		Enabled:     types.BoolValue(state == automationRuleEnabled),
		Global:      types.BoolValue(scope.Global),
		ProjectIDs:  types.SetNull(types.StringType),
		ProjectType: types.StringNull(),
	}
	if len(scope.ProjectIDs) > 0 {
		set, setDiags := types.SetValueFrom(ctx, types.StringType, scope.ProjectIDs)
		diags.Append(setDiags...)
		model.ProjectIDs = set
	}
	if scope.ProjectType != "" {
		model.ProjectType = types.StringValue(scope.ProjectType)
	}
	return model, diags
}

// jsonStrings returns the strings of a decoded JSON array, or nil for anything
// else.
func jsonStrings(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	strs := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			strs = append(strs, s)
		}
	}
	return strs
}
