resource "atlassian_jira_custom_field_context_options" "size_epics" {
  field_id   = atlassian_jira_custom_field_context.size_epics.field_id
  context_id = atlassian_jira_custom_field_context.size_epics.context_id

  options = [
    { value = "S" },
    { value = "M" },
    { value = "L" },
    { value = "XL" },
    # Kept on the issues that have it, but no longer offered.
    { value = "XXL", disabled = true },
  ]
}

output "size_option_ids" {
  value = atlassian_jira_custom_field_context_options.size_epics.option_ids
}
