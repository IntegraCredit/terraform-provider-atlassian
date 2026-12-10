resource "atlassian_jira_workflow_scheme" "example" {
  name             = "Example Workflow Scheme"
  default_workflow = atlassian_jira_workflow.example.name
}

# A scheme that projects use. Bugs move to a workflow without "In Review", so
# Jira needs to know where bugs in that status go. The provider asks Jira
# which mappings the change needs and fails before changing anything when one
# is missing.
resource "atlassian_jira_workflow_scheme" "in_use" {
  name             = "Software Workflow Scheme"
  default_workflow = atlassian_jira_workflow.example.name
  issue_type_mappings = {
    (atlassian_jira_issue_type.bug.id) = atlassian_jira_workflow.bug.name
  }

  status_mappings = [{
    issue_type_id = atlassian_jira_issue_type.bug.id
    old_status_id = atlassian_jira_status.in_review.id
    new_status_id = atlassian_jira_status.in_progress.id
  }]
}
