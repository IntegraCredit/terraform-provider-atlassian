resource "atlassian_jira_priority" "urgent" {
  name         = "Urgent"
  description  = "Drop everything else."
  status_color = "#d04437"
  # One of the avatar IDs GET /rest/api/3/avatar/priority/system lists.
  avatar_id = 10500
}
