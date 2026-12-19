package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &workflowDataSource{}

// NewWorkflowDataSource returns a new workflow data source.
func NewWorkflowDataSource() datasource.DataSource {
	return &workflowDataSource{}
}

type workflowDataSource struct {
	client *atlassian.Client
}

type workflowDataSourceModel struct {
	Name             types.String `tfsdk:"name"`
	ID               types.String `tfsdk:"id"`
	Description      types.String `tfsdk:"description"`
	Statuses         types.List   `tfsdk:"statuses"`
	StatusProperties types.Map    `tfsdk:"status_properties"`
	Transitions      types.Map    `tfsdk:"transitions"`
}

func (d *workflowDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_workflow"
}

func (d *workflowDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud workflow by name. It reads the workflow " +
			"through Jira's bulk workflow API, as the `atlassian_jira_workflow` resource does, and gives its " +
			"statuses, status properties and transitions in the resource's form.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The name of the workflow to look up.",
				Required:    true,
			},
			"id": schema.StringAttribute{
				Description: "The entity ID (UUID) of the workflow.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the workflow.",
				Computed:    true,
			},
			"statuses": schema.ListAttribute{
				Description: "The IDs of the statuses the workflow uses, in Jira's order.",
				Computed:    true,
				ElementType: types.StringType,
			},
			"status_properties": schema.MapAttribute{
				Description: "The properties of the workflow's statuses, keyed by status ID. A status with " +
					"no properties is not listed.",
				Computed:    true,
				ElementType: statusPropertiesType,
			},
			"transitions": schema.MapAttribute{
				Description: "The workflow's transitions, keyed by transition ID, in the form of the " +
					"`transitions` attribute of the `atlassian_jira_workflow` resource.",
				Computed:    true,
				ElementType: workflowTransitionObjectType(),
			},
		},
	}
}

func (d *workflowDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

// Read looks the workflow up by name through the bulk read,
// POST /rest/api/3/workflows.
func (d *workflowDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config workflowDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()
	found, statusIDs, err := readWorkflow(ctx, d.client, workflowReadRequest{WorkflowNames: []string{name}})
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow", err.Error())
		return
	}
	if found == nil {
		resp.Diagnostics.AddError("Workflow not found", fmt.Sprintf("No workflow found with name %q", name))
		return
	}

	// The resource's model takes what the read gives; the data source keeps
	// Jira's status order.
	var model workflowResourceModel
	model.Statuses = types.ListNull(types.StringType)
	resp.Diagnostics.Append(applyWorkflowRead(ctx, &model, found, statusIDs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.ID = model.ID
	config.Description = model.Description
	config.Statuses = model.Statuses
	config.StatusProperties = model.StatusProperties
	config.Transitions = model.Transitions
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
