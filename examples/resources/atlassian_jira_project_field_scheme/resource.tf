resource "atlassian_jira_project_field_scheme" "example" {
  project_id      = atlassian_jira_project.example.id
  field_scheme_id = atlassian_jira_field_scheme.example.id
}
