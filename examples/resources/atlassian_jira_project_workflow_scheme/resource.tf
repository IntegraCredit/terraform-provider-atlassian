resource "atlassian_jira_project_workflow_scheme" "example" {
  project_id         = atlassian_jira_project.example.id
  workflow_scheme_id = atlassian_jira_workflow_scheme.example.id

  # The project's issues of type 10001 that are in status 10100 move to
  # status 3, because the scheme gives that issue type a workflow without
  # status 10100. Remove the entry once the switch is applied.
  status_mappings = [{
    issue_type_id = "10001"
    old_status_id = "10100"
    new_status_id = "3"
  }]
}
