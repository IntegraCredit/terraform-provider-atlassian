package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var _ datasource.DataSource = &screenDataSource{}

// NewScreenDataSource returns a new screen data source.
func NewScreenDataSource() datasource.DataSource {
	return &screenDataSource{}
}

type screenDataSource struct {
	client *atlassian.Client
}

type screenDataSourceModel struct {
	ID          types.String               `tfsdk:"id"`
	Name        types.String               `tfsdk:"name"`
	Description types.String               `tfsdk:"description"`
	Tabs        []screenDataSourceTabModel `tfsdk:"tabs"`
}

type screenDataSourceTabModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

func (d *screenDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_screen"
}

func (d *screenDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to look up a Jira Cloud screen by name, with its tabs.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the screen.",
				Computed:    true,
			},
			"name": schema.StringAttribute{
				Description: "The name of the screen to look up.",
				Required:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the screen.",
				Computed:    true,
			},
			"tabs": schema.ListNestedAttribute{
				Description: "The screen's tabs in Jira's order. Jira creates every screen with one tab, so for a " +
					"new screen `tabs[0].id` is that tab. Use it as `tab_id` of `atlassian_jira_screen_tab_fields` " +
					"to put fields on it, rather than adding a second tab with `atlassian_jira_screen_tab`. " +
					"Do not use it with `atlassian_jira_screen_tab_field`: renaming the screen makes the ID " +
					"unknown at plan time, and that resource is then replaced, which removes its field and " +
					"adds it back at the end of the tab.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Description: "The ID of the tab.",
							Computed:    true,
						},
						"name": schema.StringAttribute{
							Description: "The name of the tab.",
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *screenDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *screenDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config screenDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()

	startAt := 0
	maxResults := 100

	for {
		// Jira's queryString is a case-insensitive partial match, so the
		// loop below still looks for the exact name.
		apiPath := fmt.Sprintf("/rest/api/3/screens?queryString=%s&maxResults=%d&startAt=%d",
			atlassian.QueryEscape(name), maxResults, startAt)

		var page struct {
			Values  []json.RawMessage `json:"values"`
			IsLast  bool              `json:"isLast"`
			StartAt int               `json:"startAt"`
			Total   int               `json:"total"`
		}

		statusCode, err := d.client.GetWithStatus(ctx, apiPath, &page)
		if err != nil {
			resp.Diagnostics.AddError("Error reading screens", err.Error())
			return
		}
		if statusCode == http.StatusNotFound {
			break
		}

		for _, raw := range page.Values {
			var s screenAPIResponse
			if err := json.Unmarshal(raw, &s); err != nil {
				resp.Diagnostics.AddError("Error parsing screen", err.Error())
				return
			}
			if s.Name == name {
				config.ID = types.StringValue(fmt.Sprintf("%d", s.ID))
				config.Name = types.StringValue(s.Name)
				config.Description = types.StringValue(s.Description)
				config.Tabs, err = d.readTabs(ctx, config.ID.ValueString())
				if err != nil {
					resp.Diagnostics.AddError("Error reading screen tabs", err.Error())
					return
				}
				resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
				return
			}
		}

		if page.IsLast || len(page.Values) == 0 {
			break
		}

		startAt += len(page.Values)
	}

	resp.Diagnostics.AddError(
		"Screen not found",
		fmt.Sprintf("No screen found with name %q", name),
	)
}

// readTabs returns the screen's tabs in Jira's order.
func (d *screenDataSource) readTabs(ctx context.Context, screenID string) ([]screenDataSourceTabModel, error) {
	apiPath := fmt.Sprintf("/rest/api/3/screens/%s/tabs", atlassian.PathEscape(screenID))

	var tabs []screenTabAPIResponse
	if err := d.client.Get(ctx, apiPath, &tabs); err != nil {
		return nil, err
	}

	result := make([]screenDataSourceTabModel, 0, len(tabs))
	for _, tab := range tabs {
		result = append(result, screenDataSourceTabModel{
			ID:   types.StringValue(fmt.Sprintf("%d", tab.ID)),
			Name: types.StringValue(tab.Name),
		})
	}
	return result, nil
}
