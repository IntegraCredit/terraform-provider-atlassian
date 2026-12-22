package jira

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ datasource.DataSource                   = &automationRuleDataSource{}
	_ datasource.DataSourceWithValidateConfig = &automationRuleDataSource{}
)

// NewAutomationRuleDataSource returns a new Jira automation rule data source.
func NewAutomationRuleDataSource() datasource.DataSource {
	return &automationRuleDataSource{}
}

type automationRuleDataSource struct {
	client *atlassian.Client
}

type automationRuleDataSourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Rule        types.String `tfsdk:"rule"`
	Enabled     types.Bool   `tfsdk:"enabled"`
	Global      types.Bool   `tfsdk:"global"`
	ProjectIDs  types.Set    `tfsdk:"project_ids"`
	ProjectType types.String `tfsdk:"project_type"`
}

func (d *automationRuleDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_automation_rule"
}

func (d *automationRuleDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to read a Jira Cloud automation rule by UUID or by name. " +
			"Like the resource, it needs an API token of a Jira administrator.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The UUID of the rule. Set id or name.",
				Optional:    true,
				Computed:    true,
			},
			"name": schema.StringAttribute{
				Description: "The name of the rule. Set id or name. The name must match exactly one rule.",
				Optional:    true,
				Computed:    true,
			},
			"rule": schema.StringAttribute{
				Description: "The rule as JSON, as the resource's rule attribute shows it: without uuid, state, " +
					"ruleScopeARIs, created and updated.",
				Computed: true,
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the rule runs.",
				Computed:    true,
			},
			"global": schema.BoolAttribute{
				Description: "Whether the rule runs in every project of the site.",
				Computed:    true,
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects the rule runs in.",
				ElementType: types.StringType,
				Computed:    true,
			},
			"project_type": schema.StringAttribute{
				Description: "The project type the rule runs in, in all its projects.",
				Computed:    true,
			},
		},
	}
}

func (d *automationRuleDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*atlassian.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *atlassian.Client, got: %T", req.ProviderData),
		)
		return
	}

	d.client = client
}

// ValidateConfig requires id or name, not both.
func (d *automationRuleDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var config automationRuleDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.ID.IsUnknown() || config.Name.IsUnknown() {
		return
	}
	if config.ID.IsNull() == config.Name.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid automation rule lookup", "Set exactly one of id or name.")
	}
}

func (d *automationRuleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config automationRuleDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	automation, err := d.client.Automation(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}
	cloudID, err := d.client.CloudID(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}

	uuid := config.ID.ValueString()
	if config.ID.IsNull() {
		uuid, err = findAutomationRuleByName(ctx, automation, config.Name.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Error finding automation rule", err.Error())
			return
		}
	}

	rule, found, err := getAutomationRule(ctx, automation, uuid)
	if err != nil {
		resp.Diagnostics.AddError("Error reading automation rule", err.Error())
		return
	}
	if !found {
		resp.Diagnostics.AddError("Automation rule not found", fmt.Sprintf("No automation rule has UUID %q.", uuid))
		return
	}

	model, diags := automationRuleModelFromAPI(ctx, uuid, rule, cloudID)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	name, _ := rule["name"].(string)
	state := automationRuleDataSourceModel{
		ID:          model.ID,
		Name:        types.StringValue(name),
		Rule:        types.StringValue(model.Rule.ValueString()),
		Enabled:     model.Enabled,
		Global:      model.Global,
		ProjectIDs:  model.ProjectIDs,
		ProjectType: model.ProjectType,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// findAutomationRuleByName returns the UUID of the one rule with the name.
func findAutomationRuleByName(ctx context.Context, automation *atlassian.Client, name string) (string, error) {
	summaries, err := listAutomationRuleSummaries(ctx, automation)
	if err != nil {
		return "", err
	}

	var uuids []string
	for _, summary := range summaries {
		if summary.Name == name {
			uuids = append(uuids, summary.UUID)
		}
	}

	switch len(uuids) {
	case 0:
		return "", fmt.Errorf("no automation rule is named %q", name)
	case 1:
		return uuids[0], nil
	default:
		return "", fmt.Errorf("%d automation rules are named %q (%s); look one up by id", len(uuids), name, strings.Join(uuids, ", "))
	}
}
