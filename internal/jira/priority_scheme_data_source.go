package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &prioritySchemeDataSource{}

// NewPrioritySchemeDataSource returns a new priority scheme data source.
func NewPrioritySchemeDataSource() datasource.DataSource {
	return &prioritySchemeDataSource{}
}

type prioritySchemeDataSource struct {
	client *atlassian.Client
}

type prioritySchemeDataSourceModel struct {
	Name              types.String `tfsdk:"name"`
	ID                types.String `tfsdk:"id"`
	Description       types.String `tfsdk:"description"`
	DefaultPriorityID types.String `tfsdk:"default_priority_id"`
	IsDefault         types.Bool   `tfsdk:"is_default"`
	PriorityIDs       types.Set    `tfsdk:"priority_ids"`
	ProjectIDs        types.Set    `tfsdk:"project_ids"`
}

func (d *prioritySchemeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_priority_scheme"
}

func (d *prioritySchemeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud priority scheme by name, with its priorities and projects.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the priority scheme to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the priority scheme.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the priority scheme.",
				Computed:    true,
			},
			"default_priority_id": schema.StringAttribute{
				Description: "The ID of the scheme's default priority.",
				Computed:    true,
			},
			"is_default": schema.BoolAttribute{
				Description: "Whether the scheme is Jira's default priority scheme, which projects without another scheme use.",
				Computed:    true,
			},
			"priority_ids": schema.SetAttribute{
				Description: "The IDs of the priorities in the scheme.",
				Computed:    true,
				ElementType: types.StringType,
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects that use the scheme.",
				Computed:    true,
				ElementType: types.StringType,
			},
		},
	}
}

func (d *prioritySchemeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *prioritySchemeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config prioritySchemeDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira's name filter may match more than the name; keep the exact match.
	name := config.Name.ValueString()
	items, err := listPrioritySchemes(ctx, d.client, "schemeName="+atlassian.QueryEscape(name))
	if err != nil {
		resp.Diagnostics.AddError("Error reading priority schemes", err.Error())
		return
	}

	for _, item := range items {
		if item.Name != name {
			continue
		}
		details, err := prioritySchemeDetailsOf(ctx, d.client, item)
		if err != nil {
			resp.Diagnostics.AddError("Error reading priority scheme", err.Error())
			return
		}
		config.ID = types.StringValue(details.ID)
		config.Description = types.StringValue(details.Description)
		config.DefaultPriorityID = types.StringValue(details.DefaultPriorityID)
		config.IsDefault = types.BoolValue(details.IsDefault)
		config.PriorityIDs = stringSet(details.PriorityIDs)
		config.ProjectIDs = stringSet(details.ProjectIDs)
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
		return
	}

	resp.Diagnostics.AddError("Priority scheme not found", fmt.Sprintf("No priority scheme found with name %q", name))
}
