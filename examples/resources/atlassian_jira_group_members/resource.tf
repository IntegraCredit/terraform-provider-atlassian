resource "atlassian_jira_group" "example" {
  name = "example-group"
}

data "atlassian_jira_user" "jane" {
  email = "jane.doe@example.com"
}

data "atlassian_jira_user" "sam" {
  display_name = "Sam Lee"
}

# The group's members are exactly these users: anyone else is removed.
resource "atlassian_jira_group_members" "example" {
  group_id = atlassian_jira_group.example.group_id
  account_ids = [
    data.atlassian_jira_user.jane.account_id,
    data.atlassian_jira_user.sam.account_id,
  ]
}
