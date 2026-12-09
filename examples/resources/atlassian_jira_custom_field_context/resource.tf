resource "atlassian_jira_custom_field" "size" {
  name         = "Size"
  type         = "com.atlassian.jira.plugin.system.customfieldtypes:select"
  searcher_key = "com.atlassian.jira.plugin.system.customfieldtypes:multiselectsearcher"
}

# A context that applies the field to epics in one project.
resource "atlassian_jira_custom_field_context" "size_epics" {
  field_id       = atlassian_jira_custom_field.size.id
  name           = "Size for epics"
  project_ids    = ["10000"]
  issue_type_ids = ["10001"]
}

# Manage the global context Jira created with the field. It applies to every project
# without its own context. Jira does not let it be deleted or limited to projects.
# Once it is imported, remove the data source and the import block before renaming
# it, because the data source finds it by name.
data "atlassian_jira_custom_field_context" "size_default" {
  field_id = atlassian_jira_custom_field.size.id
  name     = "Default field context for Size"
}

import {
  to = atlassian_jira_custom_field_context.size_default
  id = data.atlassian_jira_custom_field_context.size_default.id
}

resource "atlassian_jira_custom_field_context" "size_default" {
  field_id    = atlassian_jira_custom_field.size.id
  name        = "Default field context for Size"
  description = "Every project without its own context"
}
