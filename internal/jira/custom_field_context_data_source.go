package jira

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ datasource.DataSource                   = &customFieldContextDataSource{}
	_ datasource.DataSourceWithValidateConfig = &customFieldContextDataSource{}
)

// NewCustomFieldContextDataSource returns a new custom field context data source.
func NewCustomFieldContextDataSource() datasource.DataSource {
	return &customFieldContextDataSource{}
}

type customFieldContextDataSource struct {
	client *atlassian.Client
}

type customFieldContextDataSourceModel struct {
	ID           types.String `tfsdk:"id"`
	FieldID      types.String `tfsdk:"field_id"`
	ContextID    types.String `tfsdk:"context_id"`
	Name         types.String `tfsdk:"name"`
	Global       types.Bool   `tfsdk:"global"`
	Description  types.String `tfsdk:"description"`
	ProjectIDs   types.Set    `tfsdk:"project_ids"`
	IssueTypeIDs types.Set    `tfsdk:"issue_type_ids"`
	Options      types.List   `tfsdk:"options"`
	OptionIDs    types.Map    `tfsdk:"option_ids"`
}

func (d *customFieldContextDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_custom_field_context"
}

func (d *customFieldContextDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a context of a Jira Cloud custom field, with its projects, " +
			"issue types and options. Set `name` to find a context by name, or `global = true` to find the " +
			"field's global context, which applies to every project and every issue type. Jira creates the " +
			"global context with every new custom field, named `Default field context for <field name>`. Fields " +
			"made before Jira changed that name have `Default Configuration Scheme for <field name>` instead, so " +
			"`global = true` finds it on any field. Context names need not be unique: the lookup fails when " +
			"more than one context has the name.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The identifier, in the format `{field_id}/{context_id}`. Use it to import the " +
					"context into `atlassian_jira_custom_field_context`, or its options into " +
					"`atlassian_jira_custom_field_context_options`.",
				Computed: true,
			},
			"field_id": schema.StringAttribute{
				Description: "The ID of the custom field, for example `customfield_10100`.",
				Required:    true,
			},
			"name": schema.StringAttribute{
				Description: "The name of the context to look up. Set either this or `global = true`. With " +
					"`global`, it is the global context's name.",
				Optional: true,
				Computed: true,
			},
			"global": schema.BoolAttribute{
				Description: "Set to `true` to look up the field's global context, which applies to every " +
					"project and every issue type, instead of a context by `name`.",
				Optional: true,
			},
			"context_id": schema.StringAttribute{
				Description: "The ID of the context.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the context.",
				Computed:    true,
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects the context applies to. Empty when it applies to every " +
					"project.",
				Computed:    true,
				ElementType: types.StringType,
			},
			"issue_type_ids": schema.SetAttribute{
				Description: "The IDs of the issue types the context applies to. Empty when it applies to every " +
					"issue type.",
				Computed:    true,
				ElementType: types.StringType,
			},
			"options": schema.ListNestedAttribute{
				Description: "The context's options, in display order. Empty for a field type without options. " +
					"A cascading select's second-level options are left out.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"value": schema.StringAttribute{
							Description: "The text of the option.",
							Computed:    true,
						},
						"disabled": schema.BoolAttribute{
							Description: "Whether the option is disabled.",
							Computed:    true,
						},
					},
				},
			},
			"option_ids": schema.MapAttribute{
				Description: "The ID of each option, keyed by its value.",
				Computed:    true,
				ElementType: types.StringType,
			},
		},
	}
}

func (d *customFieldContextDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

// ValidateConfig requires either name or global = true, not both.
func (d *customFieldContextDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var config customFieldContextDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Name.IsUnknown() || config.Global.IsUnknown() {
		return
	}

	byName := !config.Name.IsNull()
	global := config.Global.ValueBool()
	if byName == global {
		resp.Diagnostics.AddError(
			"Invalid custom field context lookup",
			"Set either `name` or `global = true`, not both.",
		)
	}
}

func (d *customFieldContextDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config customFieldContextDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	fieldID := config.FieldID.ValueString()
	name := config.Name.ValueString()
	global := config.Global.ValueBool()

	contexts, found, err := listCustomFieldContexts(ctx, d.client, fieldID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field contexts", err.Error())
		return
	}
	if !found {
		resp.Diagnostics.AddError("Custom field not found", fmt.Sprintf("No custom field found with ID %q", fieldID))
		return
	}

	var matches []customFieldContextAPIResponse
	for _, c := range contexts {
		if (global && c.isFieldGlobal()) || (!global && c.Name == name) {
			matches = append(matches, c)
		}
	}
	wanted := fmt.Sprintf("context named %q", name)
	if global {
		wanted = "global context"
	}
	switch len(matches) {
	case 0:
		resp.Diagnostics.AddError(
			"Custom field context not found",
			fmt.Sprintf("Field %s has no %s.", fieldID, wanted),
		)
		return
	case 1:
	default:
		ids := make([]string, 0, len(matches))
		for _, c := range matches {
			ids = append(ids, c.ID)
		}
		resp.Diagnostics.AddError(
			"More than one custom field context found",
			fmt.Sprintf("Field %s has more than one %s: %s. Rename the others in Jira, so the lookup finds one.",
				fieldID, wanted, strings.Join(ids, ", ")),
		)
		return
	}
	contextID := matches[0].ID

	current, found, err := readCustomFieldContext(ctx, d.client, fieldID, contextID)
	if err == nil && !found {
		err = fmt.Errorf("context %s of field %s disappeared while it was being read", contextID, fieldID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field context", err.Error())
		return
	}

	// A field type without options, such as a user picker, answers 400.
	options, statusCode, err := readCustomFieldContextOptionsWithStatus(ctx, d.client, fieldID, contextID)
	switch {
	case statusCode == http.StatusBadRequest:
		options = nil
	case err != nil:
		resp.Diagnostics.AddError("Error reading custom field options", err.Error())
		return
	case statusCode == http.StatusNotFound:
		resp.Diagnostics.AddError(
			"Error reading custom field options",
			fmt.Sprintf("context %s of field %s disappeared while its options were being read", contextID, fieldID),
		)
		return
	}

	config.ID = types.StringValue(customFieldContextID(fieldID, contextID))
	config.ContextID = types.StringValue(contextID)
	config.Name = types.StringValue(matches[0].Name)
	config.Description = types.StringValue(current.Description)
	config.ProjectIDs = stringSet(current.ProjectIDs)
	config.IssueTypeIDs = stringSet(current.IssueTypeIDs)
	config.Options, config.OptionIDs = customFieldContextOptionsState(options)

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
