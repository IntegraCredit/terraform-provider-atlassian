# A context by name. Context names need not be unique: the lookup fails when more
# than one context has the name.
data "atlassian_jira_custom_field_context" "example" {
  field_id = "customfield_10100"
  name     = "Size for epics"
}

# The field's global context, which applies to every project and every issue type.
data "atlassian_jira_custom_field_context" "global" {
  field_id = "customfield_10100"
  global   = true
}
