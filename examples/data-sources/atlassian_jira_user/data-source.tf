# Find a user by email address. Jira hides the address of a user whose profile
# visibility settings do not share it; look such a user up by display name.
data "atlassian_jira_user" "lead" {
  email = "jane.doe@example.com"
}

data "atlassian_jira_user" "reviewer" {
  display_name = "Sam Lee"
}

resource "atlassian_jira_project" "example" {
  key              = "EXAMPLE"
  name             = "Example Project"
  project_type_key = "software"
  lead_account_id  = data.atlassian_jira_user.lead.account_id
}

resource "atlassian_jira_project_role_actor" "reviewer" {
  project_key = atlassian_jira_project.example.key
  role_id     = atlassian_jira_project_role.reviewers.id
  actor_type  = "atlassianUser"
  actor_value = data.atlassian_jira_user.reviewer.account_id
}
