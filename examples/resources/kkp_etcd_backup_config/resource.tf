resource "kkp_etcd_backup_config" "nightly" {
  cluster_id  = kkp_cluster.staging.id
  name        = "nightly"
  schedule    = "0 2 * * *"
  keep        = 14
  destination = "s3" # set up by the KKP administrator on the seed
}
