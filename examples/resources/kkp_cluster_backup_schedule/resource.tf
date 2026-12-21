resource "kkp_cluster_backup_schedule" "nightly" {
  cluster_id          = kkp_cluster.staging.id # needs backup_storage_location
  name                = "nightly"
  schedule            = "0 3 * * *"
  ttl                 = "720h"
  included_namespaces = ["shop", "payments"]
}
