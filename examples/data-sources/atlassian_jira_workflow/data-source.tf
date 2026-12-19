data "atlassian_jira_workflow" "example" {
  name = "Software Simplified Workflow"
}

# The name of each transition, by transition ID.
output "transition_names" {
  value = { for id, t in data.atlassian_jira_workflow.example.transitions : id => t.name }
}
