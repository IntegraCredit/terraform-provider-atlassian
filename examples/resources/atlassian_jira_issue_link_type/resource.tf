resource "atlassian_jira_issue_link_type" "depends" {
  name    = "Depends"
  inward  = "is needed by"
  outward = "depends on"
}
