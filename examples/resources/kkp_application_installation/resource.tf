resource "kkp_application_installation" "cert_manager" {
  cluster_id = kkp_cluster.staging.id
  name       = "cert-manager"
  namespace  = "cert-manager"

  application = "cert-manager"
  version     = "v1.17.2"

  values = yamlencode({
    installCRDs = true
  })

  helm = {
    atomic  = true
    wait    = true
    timeout = "10m"
  }
}
