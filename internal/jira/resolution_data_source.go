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

var _ datasource.DataSource = &resolutionDataSource{}

// NewResolutionDataSource returns a new resolution data source.
func NewResolutionDataSource() datasource.DataSource {
	return &resolutionDataSource{}
}

type resolutionDataSource struct {
	client *atlassian.Client
}

type resolutionDataSourceModel struct {
	Name        types.String `tfsdk:"name"`
	ID          types.String `tfsdk:"id"`
	Description types.String `tfsdk:"description"`
	IsDefault   types.Bool   `tfsdk:"is_default"`
}

func (d *resolutionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_resolution"
}

func (d *resolutionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud issue resolution by name, for example to give " +
			"a workflow rule the ID of the resolution it sets.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the resolution to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the resolution.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the resolution.",
				Computed:    true,
			},
			"is_default": schema.BoolAttribute{
				Description: "Whether the resolution is Jira's default resolution.",
				Computed:    true,
			},
		},
	}
}

func (d *resolutionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *resolutionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config resolutionDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	values, err := d.client.GetAllPages(ctx, "/rest/api/3/resolution/search")
	if err != nil {
		resp.Diagnostics.AddError("Error reading resolutions", err.Error())
		return
	}

	name := config.Name.ValueString()
	for _, raw := range values {
		var resolution resolutionAPIResponse
		if err := json.Unmarshal(raw, &resolution); err != nil {
			resp.Diagnostics.AddError("Error decoding resolution", err.Error())
			return
		}
		if resolution.Name != name {
			continue
		}
		config.ID = types.StringValue(resolution.ID)
		config.Description = types.StringValue(resolution.Description)
		config.IsDefault = types.BoolValue(resolution.Default)
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
		return
	}

	resp.Diagnostics.AddError("Resolution not found", fmt.Sprintf("No resolution found with name %q", name))
}
