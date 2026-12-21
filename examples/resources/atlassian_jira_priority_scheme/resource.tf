data "atlassian_jira_priority" "high" {
  name = "High"
}

data "atlassian_jira_priority" "medium" {
  name = "Medium"
}

data "atlassian_jira_priority" "low" {
  name = "Low"
}

# The site's default priority scheme, which the support project uses now.
# Jira adds every new priority to it.
data "atlassian_jira_priority_scheme" "default" {
  name = "Default priority scheme"
}

data "atlassian_jira_project" "support" {
  key = "SUP"
}

locals {
  support_priority_ids = [
    data.atlassian_jira_priority.high.id,
    data.atlassian_jira_priority.medium.id,
    data.atlassian_jira_priority.low.id,
  ]
}

resource "atlassian_jira_priority_scheme" "support" {
  name                = "Support priorities"
  description         = "Priorities of the support projects."
  default_priority_id = data.atlassian_jira_priority.medium.id
  priority_ids        = local.support_priority_ids
  project_ids         = [data.atlassian_jira_project.support.id]

  # Moving the support project off the default scheme needs a mapping for
  # every priority of that scheme this one lacks, whether issues have it or
  # not. The support project's issues with any of them get priority Low.
  # Remove the entries once the move is applied.
  in_mappings = {
    for id in setsubtract(data.atlassian_jira_priority_scheme.default.priority_ids, local.support_priority_ids) :
    id => data.atlassian_jira_priority.low.id
  }
}
