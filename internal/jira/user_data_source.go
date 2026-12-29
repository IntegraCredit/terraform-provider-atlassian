package jira

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ datasource.DataSource                     = &userDataSource{}
	_ datasource.DataSourceWithConfigValidators = &userDataSource{}
)

const (
	// userSearchPageSize is the page size of Jira's user search, its default.
	userSearchPageSize = 50
	// userSearchLimit is how far Jira's user search goes: it returns matches
	// "up to the thousandth user" and nothing after.
	userSearchLimit = 1000
	// userSearchListed is how many users an ambiguity error names.
	userSearchListed = 10
)

// NewUserDataSource returns a new user data source.
func NewUserDataSource() datasource.DataSource {
	return &userDataSource{}
}

type userDataSource struct {
	client *atlassian.Client
}

type userDataSourceModel struct {
	Email       types.String `tfsdk:"email"`
	DisplayName types.String `tfsdk:"display_name"`
	AccountID   types.String `tfsdk:"account_id"`
	AccountType types.String `tfsdk:"account_type"`
	Active      types.Bool   `tfsdk:"active"`
}

// userSearchResult is a user as Jira's user search returns it. Jira leaves out
// emailAddress when the user's profile visibility hides it.
type userSearchResult struct {
	AccountID    string `json:"accountId"`
	AccountType  string `json:"accountType"`
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
	Active       bool   `json:"active"`
}

func (d *userDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_user"
}

func (d *userDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Use this data source to find a Jira Cloud user's account ID by email address or display name, " +
			"for example to name a project lead or a project role actor without writing the account ID into the configuration. " +
			"It reads Jira's user search, which needs the Browse users and groups global permission: without it, Jira finds no one. " +
			"The match is exact, ignoring case, and the lookup fails unless exactly one user matches. " +
			"Jira hides a user's email address when their profile visibility settings do not share it; " +
			"such a user cannot be found by email, only by display name.",
		Attributes: map[string]schema.Attribute{
			"email": schema.StringAttribute{
				Description: "The email address of the user to find. Exactly one of `email` and `display_name` must be set. " +
					"When the lookup is by display name, the user's email address, or null when Jira hides it.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"display_name": schema.StringAttribute{
				Description: "The display name of the user to find. Exactly one of `email` and `display_name` must be set. " +
					"Jira's user search stops at 1000 users; when a search by display name reaches that limit, the lookup " +
					"fails, since a user past it may have the same name. " +
					"When the lookup is by email, the user's display name.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"account_id": schema.StringAttribute{
				Description: "The account ID of the user.",
				Computed:    true,
			},
			"account_type": schema.StringAttribute{
				Description: "The type of the account: `atlassian` for a person, `app` for an app or service account, `customer` for a Jira Service Management customer.",
				Computed:    true,
			},
			"active": schema.BoolAttribute{
				Description: "Whether the user is active.",
				Computed:    true,
			},
		},
	}
}

func (d *userDataSource) ConfigValidators(_ context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(
			path.MatchRoot("email"),
			path.MatchRoot("display_name"),
		),
	}
}

func (d *userDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *userDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config userDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	byEmail := !config.Email.IsNull()
	query, what := config.DisplayName.ValueString(), "display name"
	if byEmail {
		query, what = config.Email.ValueString(), "email"
	}
	query = strings.TrimSpace(query)

	found, complete, err := searchUsers(ctx, d.client, query)
	if err != nil {
		resp.Diagnostics.AddError("Error searching for user", err.Error())
		return
	}

	var matches []userSearchResult
	hiddenEmails := 0
	for _, user := range found {
		if byEmail {
			if user.EmailAddress == "" {
				hiddenEmails++
				continue
			}
			if strings.EqualFold(strings.TrimSpace(user.EmailAddress), query) {
				matches = append(matches, user)
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(user.DisplayName), query) {
			matches = append(matches, user)
		}
	}

	switch {
	case len(matches) == 1 && !byEmail && !complete:
		// Email addresses are unique on a site, display names are not.
		resp.Diagnostics.AddError("User not unique", fmt.Sprintf(
			"Only %s has the display name %q among the users Jira's search returned, but the search stops at %d users "+
				"and reached that limit, so another user may have the name too. Use the account ID of the one you "+
				"mean instead of this lookup.", describeUsers(matches), query, userSearchLimit))
	case len(matches) == 1:
		user := matches[0]
		config.AccountID = types.StringValue(user.AccountID)
		config.AccountType = types.StringValue(user.AccountType)
		config.Active = types.BoolValue(user.Active)
		// The attribute looked up keeps its configured value; the other one
		// takes Jira's.
		if byEmail {
			config.DisplayName = types.StringValue(user.DisplayName)
		} else {
			config.Email = types.StringNull()
			if user.EmailAddress != "" {
				config.Email = types.StringValue(user.EmailAddress)
			}
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
	case len(matches) > 1:
		resp.Diagnostics.AddError("More than one user found", fmt.Sprintf(
			"%d users have the %s %q: %s. Use the account ID of the one you mean instead of this lookup.",
			len(matches), what, query, describeUsers(matches)))
	default:
		resp.Diagnostics.AddError("User not found", userNotFoundDetail(what, query, byEmail, hiddenEmails, complete))
	}
}

// userNotFoundDetail explains why a lookup found no one, with what can cause it.
func userNotFoundDetail(what, query string, byEmail bool, hiddenEmails int, complete bool) string {
	detail := fmt.Sprintf("No user with the %s %q is visible to the provider's account.", what, query)
	if !complete {
		detail += fmt.Sprintf(" Jira's user search stops at %d users, and this search reached that limit before an exact match.", userSearchLimit)
	}
	if byEmail {
		if hiddenEmails > 0 {
			detail += fmt.Sprintf(" The search found %d user(s) whose email address Jira hides, so they cannot be compared with it.", hiddenEmails)
		}
		detail += " Jira hides a user's email address when their profile visibility settings do not share it. Look the user up by display_name, or use their account ID."
	}
	detail += " Jira's user search also finds no one when the provider's account lacks the Browse users and groups global permission."
	return detail
}

// describeUsers names up to userSearchListed users as "accountId (displayName)".
func describeUsers(users []userSearchResult) string {
	names := make([]string, 0, min(len(users), userSearchListed))
	for i, user := range users {
		if i == userSearchListed {
			names = append(names, fmt.Sprintf("and %d more", len(users)-userSearchListed))
			break
		}
		names = append(names, fmt.Sprintf("%s (%s)", user.AccountID, user.DisplayName))
	}
	return strings.Join(names, ", ")
}

// searchUsers returns every user that Jira's user search finds for the query.
// Jira matches the query against the start of display names and email
// addresses, so the caller picks the exact matches. complete is false when the
// search reached Jira's limit of userSearchLimit users, which can leave out
// further matches.
//
// The search returns a bare array, not a page with isLast or total. A page that
// is shorter than asked for need not be the last, so the search goes on until a
// page comes back empty.
func searchUsers(ctx context.Context, client *atlassian.Client, query string) ([]userSearchResult, bool, error) {
	var users []userSearchResult
	seen := map[string]bool{}
	for startAt := 0; startAt < userSearchLimit; {
		apiPath := fmt.Sprintf("/rest/api/3/user/search?query=%s&startAt=%d&maxResults=%d",
			atlassian.QueryEscape(query), startAt, userSearchPageSize)
		var page []userSearchResult
		if err := client.Get(ctx, apiPath, &page); err != nil {
			return nil, false, err
		}
		if len(page) == 0 {
			return users, true, nil
		}
		for _, user := range page {
			if !seen[user.AccountID] {
				seen[user.AccountID] = true
				users = append(users, user)
			}
		}
		startAt += len(page)
	}
	return users, false, nil
}
