resource "atlassian_jira_group" "example" {
  name = "example-group"
}

data "atlassian_jira_user" "jane" {
  email = "jane.doe@example.com"
}

resource "atlassian_jira_group_membership" "jane" {
  group_id   = atlassian_jira_group.example.group_id
  account_id = data.atlassian_jira_user.jane.account_id
}
