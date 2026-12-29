data "atlassian_jira_automation_rule" "example" {
  name = "Thank the reporter"
}

output "thank_reporter_enabled" {
  value = data.atlassian_jira_automation_rule.example.enabled
}
