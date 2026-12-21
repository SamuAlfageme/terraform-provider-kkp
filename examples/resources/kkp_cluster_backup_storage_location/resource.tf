resource "kkp_cluster_backup_storage_location" "s3" {
  name              = "backups"
  bucket            = "kkp-cluster-backups"
  region            = "eu-central-1"
  access_key_id     = var.backup_access_key_id
  secret_access_key = var.backup_secret_access_key

  # For S3-compatible services such as MinIO:
  # s3_url = "https://s3.example.com"
  # config = { s3ForcePathStyle = "true" }
}

resource "kkp_cluster" "staging" {
  name              = "staging"
  datacenter        = "os-zurich"
  version           = "1.33.1"
  credential_preset = "openstack"
  openstack         = {}

  # Enables backups on the cluster.
  backup_storage_location = kkp_cluster_backup_storage_location.s3.id
}
