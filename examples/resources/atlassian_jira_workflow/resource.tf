# A new workflow, created with its transitions in one apply. Each transition
# keeps the ID given here. Left without transitions, a new workflow gets only
# an initial transition into its first status.
resource "atlassian_jira_workflow" "example" {
  name = "Example Workflow"
  statuses = [
    atlassian_jira_status.to_do.id,
    atlassian_jira_status.in_progress.id,
    atlassian_jira_status.done.id,
    atlassian_jira_status.canceled.id,
  ]

  # Issues in Done cannot be edited. Statuses left out have no properties.
  status_properties = {
    (atlassian_jira_status.done.id) = { "jira.issue.editable" = "false" }
  }

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = atlassian_jira_status.to_do.id
    }

    "11" = {
      name = "Start progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.to_do.id]
      to   = atlassian_jira_status.in_progress.id
    }

    # A back-edge.
    "21" = {
      name = "Stop progress"
      type = "DIRECTED"
      from = [atlassian_jira_status.in_progress.id]
      to   = atlassian_jira_status.to_do.id
    }

    # Fires Jira's Issue Resolved event in place of the Generic Event, so the
    # notification scheme's recipients for it are notified. Event IDs are
    # listed by GET /rest/api/3/events.
    "31" = {
      name                  = "Done"
      type                  = "DIRECTED"
      from                  = [atlassian_jira_status.in_progress.id]
      to                    = atlassian_jira_status.done.id
      custom_issue_event_id = "4"
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "10000", mode = "replace" }
      }]
    }

    # From any status, with a screen that asks for a reason.
    "41" = {
      name      = "Cancel"
      type      = "GLOBAL"
      to        = atlassian_jira_status.canceled.id
      screen_id = atlassian_jira_screen.cancel.id
    }
  }
}

# An existing workflow, imported with its transitions. A change, such as a new
# status with transitions into and out of it, is an in-place update. Keep the
# IDs of existing transitions, and give a new transition a new numeric ID.
import {
  to = atlassian_jira_workflow.development
  id = "Development Workflow" # the workflow's name or entity ID
}

resource "atlassian_jira_workflow" "development" {
  name     = "Development Workflow"
  statuses = ["10000", "3", "10001"]

  # Jira's workflow history shows this with the version the update makes.
  change_summary = "Remove the Review status"

  # This change removes status "10002" from the workflow, which projects use,
  # so the issues in it move to "3". Each removed status needs an entry, even
  # one no issue is in. Remove status_mappings once the change is applied.
  status_mappings = [{
    old_status_id = "10002"
    new_status_id = "3"
  }]

  transitions = {
    "1" = {
      name = "Create"
      type = "INITIAL"
      to   = "10000"
      validators = [{
        rule_key   = "system:check-permission-validator"
        parameters = { permissionKey = "CREATE_ISSUES" }
      }]
    }

    "11" = {
      name = "Start progress"
      type = "DIRECTED"
      from = ["10000"]
      to   = "3"
      conditions = {
        operation = "ANY"
        rules = [{
          rule_key = "system:restrict-issue-transition"
          parameters = {
            accountIds            = "allow-assignee"
            roleIds               = ""
            groupIds              = ""
            permissionKeys        = ""
            groupCustomFields     = ""
            allowUserCustomFields = ""
            denyUserCustomFields  = ""
          }
        }]
      }
    }

    "21" = {
      name = "Done"
      type = "DIRECTED"
      from = ["10000", "3"]
      to   = "10001"
      actions = [{
        rule_key   = "system:update-field"
        parameters = { field = "resolution", value = "10000", mode = "replace" }
      }]
    }

    "31" = {
      name = "Reopen"
      type = "GLOBAL"
      to   = "10000"
    }
  }
}
