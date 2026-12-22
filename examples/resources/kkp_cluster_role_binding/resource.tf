resource "kkp_cluster_role_binding" "jane" {
  cluster_id   = kkp_cluster.staging.id
  cluster_role = "cluster-admin"
  user         = "jane@example.com"
}

# An OIDC group, with the prefix the cluster's OIDC setup adds (e.g. "oidc:developers").
resource "kkp_cluster_role_binding" "developers" {
  cluster_id   = kkp_cluster.staging.id
  cluster_role = "view"
  group        = "developers"
  oidc_group   = true
}
