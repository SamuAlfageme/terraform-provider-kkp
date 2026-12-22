resource "kkp_role_binding" "developers" {
  cluster_id = kkp_cluster.staging.id
  namespace  = "apps"
  role       = "namespace-editor"
  group      = "developers"
}

resource "kkp_role_binding" "ci" {
  cluster_id                = kkp_cluster.staging.id
  namespace                 = "apps"
  role                      = "namespace-admin"
  service_account           = kkp_cluster_service_account.ci.name
  service_account_namespace = kkp_cluster_service_account.ci.namespace
}
