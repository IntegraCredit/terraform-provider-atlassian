resource "atlassian_jira_priority" "urgent" {
  name         = "Urgent"
  description  = "Drop everything else."
  status_color = "#d04437"
}
