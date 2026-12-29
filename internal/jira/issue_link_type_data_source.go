package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &issueLinkTypeDataSource{}

// NewIssueLinkTypeDataSource returns a new issue link type data source.
func NewIssueLinkTypeDataSource() datasource.DataSource {
	return &issueLinkTypeDataSource{}
}

type issueLinkTypeDataSource struct {
	client *atlassian.Client
}

type issueLinkTypeDataSourceModel struct {
	Name    types.String `tfsdk:"name"`
	ID      types.String `tfsdk:"id"`
	Inward  types.String `tfsdk:"inward"`
	Outward types.String `tfsdk:"outward"`
}

func (d *issueLinkTypeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_issue_link_type"
}

func (d *issueLinkTypeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud issue link type by name.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the issue link type to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the issue link type.",
				Computed:    true,
			},
			"inward": schema.StringAttribute{
				Description: "The phrase for the inward link.",
				Computed:    true,
			},
			"outward": schema.StringAttribute{
				Description: "The phrase for the outward link.",
				Computed:    true,
			},
		},
	}
}

func (d *issueLinkTypeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *issueLinkTypeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config issueLinkTypeDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// GET /rest/api/3/issueLinkType returns every link type, unpaginated.
	var result struct {
		IssueLinkTypes []issueLinkTypeAPIModel `json:"issueLinkTypes"`
	}
	if err := d.client.Get(ctx, "/rest/api/3/issueLinkType", &result); err != nil {
		resp.Diagnostics.AddError("Error reading issue link types", err.Error())
		return
	}

	name := config.Name.ValueString()
	for _, linkType := range result.IssueLinkTypes {
		if linkType.Name != name {
			continue
		}
		config.ID = types.StringValue(linkType.ID)
		config.Inward = types.StringValue(linkType.Inward)
		config.Outward = types.StringValue(linkType.Outward)
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
		return
	}

	resp.Diagnostics.AddError("Issue link type not found", fmt.Sprintf("No issue link type found with name %q", name))
}
