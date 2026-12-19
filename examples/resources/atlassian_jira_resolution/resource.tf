data "atlassian_jira_resolution" "done" {
  name = "Done"
}

resource "atlassian_jira_resolution" "duplicate" {
  name        = "Duplicate"
  description = "The issue repeats another."

  # When this resolution is deleted, its issues get Done.
  replace_with_id = data.atlassian_jira_resolution.done.id
}
