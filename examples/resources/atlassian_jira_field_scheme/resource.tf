data "atlassian_jira_issue_type" "story" {
  name = "Story"
}

data "atlassian_jira_issue_type" "bug" {
  name = "Bug"
}

# Owns every field of the scheme. Fields not listed are removed, except the ones
# Jira keeps in every scheme (such as summary and issuetype), which stay as Jira
# has them unless listed.
resource "atlassian_jira_field_scheme" "example" {
  name        = "Software fields"
  description = "Fields for software projects"

  fields = {
    summary  = { required = true }
    reporter = { required = true }
    labels   = {}

    # Shown on stories and bugs only, and required on bugs.
    environment = {
      available_on = [data.atlassian_jira_issue_type.story.id, data.atlassian_jira_issue_type.bug.id]
      description  = "Browser and operating system."
      work_type_overrides = {
        (data.atlassian_jira_issue_type.bug.id) = { required = true }
      }
    }

    # A multi-line text field shown as rich text.
    (atlassian_jira_custom_field.notes.id) = {
      renderer_type = "atlassian-wiki-renderer"
    }
  }
}
