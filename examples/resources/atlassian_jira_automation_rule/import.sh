# Import a rule by its UUID, which is in the rule's URL in Jira and in the API's
# rule summaries. After the import, rule holds the rule as Jira returns it.
terraform import atlassian_jira_automation_rule.example 01a29061-f1d3-74c8-b6a3-2abf3ba85994
