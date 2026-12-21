---
page_title: "Backing up clusters"
subcategory: ""
description: |-
  How etcd backups and user cluster backups differ, and how to schedule both.
---

# Backing up clusters

KKP has two independent kinds of backup. Many installations want both.

| | Etcd backups | User cluster backups |
|---|---|---|
| Contain | The Kubernetes API objects of the cluster | API objects and the files in persistent volumes, selected by namespace or label |
| Restore | The whole cluster state at once | Single namespaces or everything |
| Taken by | KKP, on the seed cluster | [Velero](https://velero.io), which KKP installs in the user cluster |
| Stored in | A destination the KKP administrator sets up on the seed | An S3 bucket of the project |
| Edition | Community and Enterprise | Enterprise |
| Resources | [`kkp_etcd_backup_config`](../resources/etcd_backup_config.md) | [`kkp_cluster_backup_storage_location`](../resources/cluster_backup_storage_location.md), [`kkp_cluster.backup_storage_location`](../resources/cluster.md), [`kkp_cluster_backup_schedule`](../resources/cluster_backup_schedule.md) |

The KKP administrator has to enable each kind in the admin panel. The provider schedules backups; run one-time backups and restores from the KKP dashboard.

## Etcd backups

```terraform
resource "kkp_etcd_backup_config" "nightly" {
  cluster_id  = kkp_cluster.staging.id
  name        = "nightly"
  schedule    = "0 2 * * *"
  keep        = 14
  destination = "s3" # ask the KKP administrator for the name
}
```

~> KKP deletes a config's backups together with the config. Destroying the resource, or changing its `name` or `cluster_id`, deletes them.

Restoring needs [etcd-launcher](https://docs.kubermatic.com/kubermatic/v2.31/cheat-sheets/etcd/etcd-launcher/) on the cluster.

## User cluster backups

```terraform
# 1. Where backups go.
resource "kkp_cluster_backup_storage_location" "s3" {
  name              = "backups"
  bucket            = "kkp-cluster-backups"
  region            = "eu-central-1"
  access_key_id     = var.backup_access_key_id
  secret_access_key = var.backup_secret_access_key
}

# 2. Enable backups on the cluster. KKP installs Velero in it.
resource "kkp_cluster" "staging" {
  name                    = "staging"
  datacenter              = "os-zurich"
  version                 = "1.33.1"
  credential_preset       = "openstack"
  openstack               = {}
  backup_storage_location = kkp_cluster_backup_storage_location.s3.id
}

# 3. When to take them. The provider waits for Velero.
resource "kkp_cluster_backup_schedule" "nightly" {
  cluster_id = kkp_cluster.staging.id
  name       = "nightly"
  schedule   = "0 3 * * *"
  ttl        = "720h" # days are not a unit
}
```

* Both the KKP control plane and the cluster's nodes must reach the S3 endpoint.
* A cluster has one storage location. Clusters can share one: KKP stores each cluster's backups under `<project id>/<cluster id>`.
* The KKP API cannot change a schedule, so the provider replaces it. Backups it has taken stay until their `ttl` ends.

~> Removing `backup_storage_location` from a cluster uninstalls Velero and its schedules. If backups were enabled in the dashboard, add the attribute before the next apply.

### Who can read the backups

Anyone with `cluster-admin` on a user cluster can read the bucket's credentials there, and with them the backups of every cluster that shares the storage location. Only share a location between clusters with the same administrators. Otherwise use a location per cluster, with its own bucket or with credentials limited to the cluster's prefix.

## Further reading

* KKP: [Automatic etcd backups and restore](https://docs.kubermatic.com/kubermatic/v2.31/tutorials-howtos/etcd-backups/), [Integrated user cluster backup](https://docs.kubermatic.com/kubermatic/v2.31/tutorials-howtos/cluster-backup/)
* Velero: [Schedule](https://velero.io/docs/v1.17/api-types/schedule/), [file system backup](https://velero.io/docs/v1.17/file-system-backup/), [S3 settings](https://github.com/velero-io/velero-plugin-for-aws/blob/main/backupstoragelocation.md) for `config`
