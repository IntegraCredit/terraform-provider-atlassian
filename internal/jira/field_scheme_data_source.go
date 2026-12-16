package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &fieldSchemeDataSource{}

// NewFieldSchemeDataSource returns a new field scheme data source.
func NewFieldSchemeDataSource() datasource.DataSource {
	return &fieldSchemeDataSource{}
}

type fieldSchemeDataSource struct {
	client *atlassian.Client
}

type fieldSchemeDataSourceModel struct {
	Name        types.String `tfsdk:"name"`
	ID          types.String `tfsdk:"id"`
	Description types.String `tfsdk:"description"`
	IsDefault   types.Bool   `tfsdk:"is_default"`
	Fields      types.Map    `tfsdk:"fields"`
}

func (d *fieldSchemeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_field_scheme"
}

func (d *fieldSchemeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud field scheme by name, with its fields in the " +
			"form the `atlassian_jira_field_scheme` resource uses. The fields include the ones Jira keeps in " +
			"every field scheme.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the field scheme to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The ID of the field scheme.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the field scheme.",
				Computed:    true,
			},
			"is_default": schema.BoolAttribute{
				Description: "Whether this is Jira's default field scheme, which projects without another field " +
					"scheme use.",
				Computed: true,
			},
			"fields": schema.MapNestedAttribute{
				Description: "The fields of the scheme, keyed by field ID.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"available_on": schema.SetAttribute{
							Description: "The IDs of the work types the field is available on. Null for every " +
								"work type.",
							Computed:    true,
							ElementType: types.StringType,
						},
						"required": schema.BoolAttribute{
							Description: "Whether the field is required on every work type it is available on, " +
								"except where `work_type_overrides` says otherwise.",
							Computed: true,
						},
						"description": schema.StringAttribute{
							Description: "The description shown with the field.",
							Computed:    true,
						},
						"renderer_type": schema.StringAttribute{
							Description: "How a text field is shown: `jira-text-renderer` or `atlassian-wiki-renderer`.",
							Computed:    true,
						},
						"work_type_overrides": schema.MapNestedAttribute{
							Description: "Settings single work types set differently, keyed by work type ID. A " +
								"null setting is the field's own.",
							Computed: true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"required": schema.BoolAttribute{
										Description: "Whether the field is required on the work type.",
										Computed:    true,
									},
									"description": schema.StringAttribute{
										Description: "The description shown with the field on the work type.",
										Computed:    true,
									},
									"renderer_type": schema.StringAttribute{
										Description: "How the text field is shown on the work type.",
										Computed:    true,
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

func (d *fieldSchemeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *fieldSchemeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config fieldSchemeDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	api := fieldSchemeAPI{client: d.client}
	name := config.Name.ValueString()

	// The query matches names and descriptions as substrings, ignoring case, so
	// keep only the exact name. Jira refuses two schemes with one name.
	schemes, err := api.list(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError("Error reading field schemes", err.Error())
		return
	}
	var found *fieldSchemeAPIScheme
	for i := range schemes {
		if schemes[i].Name == name {
			found = &schemes[i]
			break
		}
	}
	if found == nil {
		resp.Diagnostics.AddError("Field scheme not found", fmt.Sprintf("No field scheme found with name %q", name))
		return
	}

	current, err := api.fields(ctx, found.ID.String())
	if err != nil {
		resp.Diagnostics.AddError("Error reading the fields of the field scheme", err.Error())
		return
	}
	if current == nil {
		// Deleted between the search and this read.
		resp.Diagnostics.AddError("Field scheme not found", fmt.Sprintf("No field scheme found with name %q", name))
		return
	}
	fields, _ := schemeStateFields(nil, current, true)

	config.ID = types.StringValue(found.ID.String())
	config.Description = types.StringValue(found.Description)
	config.IsDefault = types.BoolValue(found.IsDefault)
	config.Fields = schemeFieldsToModel(fields, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
