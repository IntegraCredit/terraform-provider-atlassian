data "atlassian_jira_resolution" "done" {
  name = "Done"
}

data "atlassian_jira_status" "to_do" {
  name = "To Do"
}

data "atlassian_jira_status" "done" {
  name = "Done"
}

# A workflow whose Done transition resolves the issue as Done.
resource "atlassian_jira_workflow" "example" {
  name     = "Example workflow"
  statuses = [data.atlassian_jira_status.to_do.id, data.atlassian_jira_status.done.id]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = data.atlassian_jira_status.to_do.id
    }

    "11" = {
      name = "Done"
      type = "DIRECTED"
      from = [data.atlassian_jira_status.to_do.id]
      to   = data.atlassian_jira_status.done.id
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = data.atlassian_jira_resolution.done.id, mode = "replace" }
      }]
    }
  }
}
