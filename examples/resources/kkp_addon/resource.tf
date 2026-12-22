resource "kkp_addon" "node_exporter" {
  cluster_id = kkp_cluster.staging.id
  name       = "node-exporter"
}

resource "kkp_addon" "autoscaler" {
  cluster_id             = kkp_cluster.staging.id
  name                   = "cluster-autoscaler"
  continuously_reconcile = true

  variables = jsonencode({
    scaleDownUnneededTime = "10m"
  })
}
