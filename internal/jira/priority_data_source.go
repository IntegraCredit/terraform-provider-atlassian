package jira

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &priorityDataSource{}

// NewPriorityDataSource returns a new priority data source.
func NewPriorityDataSource() datasource.DataSource {
	return &priorityDataSource{}
}

type priorityDataSource struct {
	client *atlassian.Client
}

type priorityDataSourceModel struct {
	Name        types.String `tfsdk:"name"`
	ID          types.String `tfsdk:"id"`
	Description types.String `tfsdk:"description"`
	StatusColor types.String `tfsdk:"status_color"`
	AvatarID    types.Int64  `tfsdk:"avatar_id"`
	IconURL     types.String `tfsdk:"icon_url"`
}

func (d *priorityDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_priority"
}

func (d *priorityDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud issue priority by name.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the priority to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the priority.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the priority.",
				Computed:    true,
			},
			"status_color": schema.StringAttribute{
				Description: "The color of the priority.",
				Computed:    true,
			},
			"avatar_id": schema.Int64Attribute{
				Description: "The ID of the priority's icon, when it has one from the avatars of type priority.",
				Computed:    true,
			},
			"icon_url": schema.StringAttribute{
				Description: "The URL of the priority's icon.",
				Computed:    true,
			},
		},
	}
}

func (d *priorityDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *priorityDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config priorityDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira's name filter may match more than the name; keep the exact match.
	name := config.Name.ValueString()
	values, err := d.client.GetAllPages(ctx, "/rest/api/3/priority/search?priorityName="+atlassian.QueryEscape(name))
	if err != nil {
		resp.Diagnostics.AddError("Error reading priorities", err.Error())
		return
	}

	for _, raw := range values {
		var priority priorityAPIResponse
		if err := json.Unmarshal(raw, &priority); err != nil {
			resp.Diagnostics.AddError("Error decoding priority", err.Error())
			return
		}
		if priority.Name != name {
			continue
		}
		config.ID = types.StringValue(priority.ID)
		config.Description = types.StringValue(priority.Description)
		config.StatusColor = types.StringValue(priority.StatusColor)
		config.AvatarID = types.Int64PointerValue(priority.AvatarID)
		config.IconURL = types.StringValue(priority.IconURL)
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
		return
	}

	resp.Diagnostics.AddError("Priority not found", fmt.Sprintf("No priority found with name %q", name))
}
