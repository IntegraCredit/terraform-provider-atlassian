data "atlassian_jira_priority" "high" {
  name = "High"
}

data "atlassian_jira_priority" "medium" {
  name = "Medium"
}

data "atlassian_jira_priority" "low" {
  name = "Low"
}

data "atlassian_jira_priority" "lowest" {
  name = "Lowest"
}

data "atlassian_jira_project" "support" {
  key = "SUP"
}

resource "atlassian_jira_priority_scheme" "support" {
  name                = "Support priorities"
  description         = "Priorities of the support projects."
  default_priority_id = data.atlassian_jira_priority.medium.id
  priority_ids = [
    data.atlassian_jira_priority.high.id,
    data.atlassian_jira_priority.medium.id,
    data.atlassian_jira_priority.low.id,
  ]
  project_ids = [data.atlassian_jira_project.support.id]

  # The support project's issues with priority Lowest, which this scheme
  # lacks, get priority Low. Remove the entry once it is applied.
  in_mappings = {
    (data.atlassian_jira_priority.lowest.id) = data.atlassian_jira_priority.low.id
  }
}
