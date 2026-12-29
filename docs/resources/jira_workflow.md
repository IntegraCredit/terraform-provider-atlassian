---
page_title: "atlassian_jira_workflow Resource"
subcategory: ""
description: |-
    Manages a Jira Cloud workflow: its name, description, statuses, status properties and transitions. A change to an existing workflow is an in-place update, never a replacement. The provider sends the whole workflow to Jira's bulk update API once Jira has validated it, and keeps what it does not manage as Jira holds it: the diagram layout, status approvals and the IDs of rules that stay. A transition's screen is managed through its screen_id, or screen_rule for an app's screen. Jira applies the update to the live workflow, even when projects use it, with no draft workflow scheme. Removing a status from a workflow that projects use moves the issues in it as status_mappings says. A new name is refused before Jira changes anything, because Jira's API cannot rename a workflow. A new workflow is created in one request with its statuses and its transitions, which keep their configured IDs, once Jira has validated it. Without transitions, a new workflow gets only an initial transition into the first status, and Jira warns that the other statuses cannot be reached. The provider sends no diagram layout, so a new workflow's statuses have none until they are arranged in Jira's workflow editor.
---

# atlassian_jira_workflow (Resource)

Manages a Jira Cloud workflow: its name, description, statuses, status properties and transitions. A change to an existing workflow is an in-place update, never a replacement. The provider sends the whole workflow to Jira's bulk update API once Jira has validated it, and keeps what it does not manage as Jira holds it: the diagram layout, status approvals and the IDs of rules that stay. A transition's screen is managed through its `screen_id`, or `screen_rule` for an app's screen. Jira applies the update to the live workflow, even when projects use it, with no draft workflow scheme. Removing a status from a workflow that projects use moves the issues in it as `status_mappings` says. A new `name` is refused before Jira changes anything, because Jira's API cannot rename a workflow. A new workflow is created in one request with its statuses and its `transitions`, which keep their configured IDs, once Jira has validated it. Without `transitions`, a new workflow gets only an initial transition into the first status, and Jira warns that the other statuses cannot be reached. The provider sends no diagram layout, so a new workflow's statuses have none until they are arranged in Jira's workflow editor.

## Example Usage

```terraform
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
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) The name of the workflow. Jira's API cannot rename a workflow, so a plan that changes it fails; rename the workflow in Jira, then change this to match.
- `statuses` (List of String) The IDs of the statuses the workflow uses. When `transitions` is left out, a new workflow's initial transition goes to the first. When the workflow is read, the order in state is kept if Jira holds the same statuses; an import takes Jira's order. A status can be added to a workflow in use. Removing one from a workflow that projects use needs a `status_mappings` entry for it.

### Optional

- `change_summary` (String) A description of the change, shown against the new version in the workflow's history. Every update the provider makes sends it, so change it with the change it describes. Jira takes it only on updates and does not return it, so it is not read back or imported, and changing only it changes nothing in Jira.
- `description` (String) The description of the workflow.
- `status_mappings` (Attributes Set) Where the issues go when an update removes their status from a workflow that projects use. Each entry moves the issues in one removed status to a status the workflow keeps, in every project and issue type that uses the workflow. Each removed status needs an entry, even one no issue is in, and the update fails before Jira changes anything when one is missing. The provider sends only the entries Jira needs, with a warning about the others. Jira does not keep them, so they are not read back or imported, and changing only them changes nothing in Jira. Remove them once the change is applied: entries left in the configuration apply to any later change that removes the same status, which then does not stop to ask for one. (see [below for nested schema](#nestedatt--status_mappings))
- `status_properties` (Map of Map of String) The properties of the workflow's statuses, keyed by status ID, such as `jira.issue.editable = "false"` to stop issues in a status from being edited. Leave it out to ignore them; they are still read into state, and an update keeps them as Jira holds them. When set, it is the whole set: a status left out has no properties, and an update removes any it has. A new workflow left without it has none. A status with no properties is not listed, so each entry needs at least one property.
- `transitions` (Attributes Map) The workflow's transitions, keyed by transition ID. Leave it out to ignore the transitions; they are still read into state, and an update keeps them as Jira holds them. A new workflow left without them gets only an initial transition, ID `1`, into the first status. When set, it is the whole list: a new workflow is created with exactly these transitions and IDs, and on an update a transition left out is removed. Keep the IDs of existing transitions; a new transition needs a new numeric ID, such as the highest ID plus 10. (see [below for nested schema](#nestedatt--transitions))

### Read-Only

- `id` (String) The entity ID (UUID) of the workflow.
- `version` (Attributes) The workflow's current version. Jira needs it to update the workflow. (see [below for nested schema](#nestedatt--version))

<a id="nestedatt--status_mappings"></a>
### Nested Schema for `status_mappings`

Required:

- `new_status_id` (String) The ID of the status the issues move to. It must be one of `statuses`.
- `old_status_id` (String) The ID of the status the update removes.


<a id="nestedatt--transitions"></a>
### Nested Schema for `transitions`

Required:

- `name` (String) The transition's name.
- `type` (String) `INITIAL` (creates the issue), `DIRECTED` (from the statuses in `from`) or `GLOBAL` (from any status).

Optional:

- `actions` (Attributes List) The transition's post functions, in the order they run. Defaults to none. (see [below for nested schema](#nestedatt--transitions--actions))
- `conditions` (Attributes) The transition's conditions, as a group of rules and nested groups. Omit conditions instead of specifying a group with no rules and no groups. (see [below for nested schema](#nestedatt--transitions--conditions))
- `custom_issue_event_id` (String) The ID of the event the transition fires in place of Jira's default, the Generic Event (13), for a notification scheme to act on. Event IDs are listed by `GET /rest/api/3/events`; Jira does not check that the event exists. Leave it out for the Generic Event, which Jira stores as no event, so 13 is refused: when `transitions` is set, a transition that fires another event in Jira goes back to the Generic Event on the next update. With `transitions` left out, events stay as Jira holds them.
- `description` (String) The transition's description. Defaults to an empty string.
- `from` (Set of String) The IDs of the statuses a `DIRECTED` transition starts from. Empty for `INITIAL` and `GLOBAL` transitions, which is the default.
- `properties` (Map of String) The transition's properties. Defaults to none.
- `screen_id` (String) The ID of the screen shown when the transition is made, for example to collect fields. Leave it and `screen_rule` out for no screen: when `transitions` is set, a transition that has a screen in Jira loses it on the next update. With `transitions` left out, screens stay as Jira holds them.
- `screen_rule` (Attributes) A screen rule from a Forge or Connect app, which asks for input when the transition is made, in place of a Jira screen. A screen rule other than `system:transition-screen` is read into it. It cannot be set with `screen_id`, which names a Jira screen. Leave both out for no screen: when `transitions` is set, a transition that has an app's screen rule in Jira loses it on the next update. (see [below for nested schema](#nestedatt--transitions--screen_rule))
- `to` (String) The ID of the status the transition goes to.
- `triggers` (Attributes List) The transition's triggers. Defaults to none. (see [below for nested schema](#nestedatt--transitions--triggers))
- `validators` (Attributes List) The transition's validators. Defaults to none. (see [below for nested schema](#nestedatt--transitions--validators))

<a id="nestedatt--transitions--actions"></a>
### Nested Schema for `transitions.actions`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.


<a id="nestedatt--transitions--conditions"></a>
### Nested Schema for `transitions.conditions`

Required:

- `operation` (String) `ALL` passes when every rule and group in this group passes; `ANY` when at least one does.

Optional:

- `groups` (Attributes List) Condition groups nested in this group. The provider holds 5 levels of groups; reading a workflow nested deeper fails. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups))
- `rules` (Attributes List) The conditions in this group. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--rules))

<a id="nestedatt--transitions--conditions--groups"></a>
### Nested Schema for `transitions.conditions.groups`

Required:

- `operation` (String) `ALL` passes when every rule and group in this group passes; `ANY` when at least one does.

Optional:

- `groups` (Attributes List) Condition groups nested in this group. The provider holds 5 levels of groups; reading a workflow nested deeper fails. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups))
- `rules` (Attributes List) The conditions in this group. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--rules))

<a id="nestedatt--transitions--conditions--groups--groups"></a>
### Nested Schema for `transitions.conditions.groups.groups`

Required:

- `operation` (String) `ALL` passes when every rule and group in this group passes; `ANY` when at least one does.

Optional:

- `groups` (Attributes List) Condition groups nested in this group. The provider holds 5 levels of groups; reading a workflow nested deeper fails. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups--groups))
- `rules` (Attributes List) The conditions in this group. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups--rules))

<a id="nestedatt--transitions--conditions--groups--groups--groups"></a>
### Nested Schema for `transitions.conditions.groups.groups.groups`

Required:

- `operation` (String) `ALL` passes when every rule and group in this group passes; `ANY` when at least one does.

Optional:

- `groups` (Attributes List) Condition groups nested in this group. The provider holds 5 levels of groups; reading a workflow nested deeper fails. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups--groups--groups))
- `rules` (Attributes List) The conditions in this group. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups--groups--rules))

<a id="nestedatt--transitions--conditions--groups--groups--groups--groups"></a>
### Nested Schema for `transitions.conditions.groups.groups.groups.groups`

Required:

- `operation` (String) `ALL` passes when every rule and group in this group passes; `ANY` when at least one does.

Optional:

- `rules` (Attributes List) The conditions in this group. Defaults to none. (see [below for nested schema](#nestedatt--transitions--conditions--groups--groups--groups--groups--rules))

<a id="nestedatt--transitions--conditions--groups--groups--groups--groups--rules"></a>
### Nested Schema for `transitions.conditions.groups.groups.groups.groups.rules`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--transitions--conditions--groups--groups--groups--rules"></a>
### Nested Schema for `transitions.conditions.groups.groups.groups.rules`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--transitions--conditions--groups--groups--rules"></a>
### Nested Schema for `transitions.conditions.groups.groups.rules`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--transitions--conditions--groups--rules"></a>
### Nested Schema for `transitions.conditions.groups.rules`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--transitions--conditions--rules"></a>
### Nested Schema for `transitions.conditions.rules`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--transitions--screen_rule"></a>
### Nested Schema for `transitions.screen_rule`

Required:

- `rule_key` (String) The rule's key, as the app defines it. For a Jira screen, set `screen_id` instead of `system:transition-screen`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Defaults to none.


<a id="nestedatt--transitions--triggers"></a>
### Nested Schema for `transitions.triggers`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.


<a id="nestedatt--transitions--validators"></a>
### Nested Schema for `transitions.validators`

Required:

- `rule_key` (String) The rule's key, for example `system:update-field`.

Optional:

- `parameters` (Map of String) The rule's parameters, exactly as Jira stores them. Jira often stores parameters with empty values; list those too. One left out fails the apply after Jira has made the change: a new workflow is then tainted, and its state shows the parameters Jira stores. Defaults to none.



<a id="nestedatt--version"></a>
### Nested Schema for `version`

Read-Only:

- `id` (String) The version's ID.
- `number` (Number) The version number. Jira raises it on every change.

## Import

Import is supported using the following syntax:

```shell
# Import a workflow by its entity ID or by its name.
terraform import atlassian_jira_workflow.development 4d8f5a78-e5e2-4357-8757-5b04a3c719e7
terraform import atlassian_jira_workflow.development "Development Workflow"
```
