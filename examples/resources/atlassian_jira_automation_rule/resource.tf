variable "rule_owner_account_id" {
  description = "Account ID of the rule's owner, who gets its error emails."
  type        = string
}

data "atlassian_jira_project" "support" {
  key = "SUP"
}

# Comment on each new work item in one project. To find a component's JSON,
# build the rule in Jira, import it and read its rule attribute.
resource "atlassian_jira_automation_rule" "thank_reporter" {
  rule = jsonencode({
    name            = "Thank the reporter"
    description     = "Managed by Terraform"
    authorAccountId = var.rule_owner_account_id
    # The Automation for Jira app runs the rule.
    actor               = { type = "ACCOUNT_ID", actor = "557058:f58131cb-b67d-43c7-b30d-6b58d40bd077" }
    canOtherRuleTrigger = false
    notifyOnError       = "FIRSTERROR"
    writeAccessType     = "UNRESTRICTED"
    trigger = {
      component = "TRIGGER"
      type      = "jira.issue.event.trigger:created"
      value = {
        eventKey   = "jira:issue_created"
        issueEvent = "issue_created"
      }
    }
    components = [{
      component = "ACTION"
      type      = "jira.issue.comment"
      value     = { comment = "Thanks for the report.", publicComment = true }
    }]
  })

  project_ids = [data.atlassian_jira_project.support.id]
}
