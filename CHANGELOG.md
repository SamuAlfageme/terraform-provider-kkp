# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Resource `kkp_etcd_backup_config`: scheduled backups of a cluster's etcd.
- Resource `kkp_cluster_backup_storage_location`: an S3 bucket for user cluster backups (Enterprise Edition).
- Resource `kkp_cluster_backup_schedule`: scheduled backups of the workloads and volumes in a user cluster (Enterprise Edition).
- Guide "Backing up clusters".
- Resource `kkp_cluster_role_binding`: binds a user, a group (optionally with the cluster's OIDC groups prefix) or a service account to a cluster role in a user cluster.
- Resource `kkp_role_binding`: binds a user, a group or a service account to a role in a namespace of a user cluster.
- Resource `kkp_addon`: installs an addon in a user cluster, with its variables.
- Resource `kkp_application_installation`: installs an application from the KKP catalog in a user cluster, with Helm values and deploy options.
- `kkp_cluster`: `backup_storage_location` enables user cluster backups. If backups were enabled outside of the provider, set it before the next apply: leaving it out disables them.

### Fixed

- `kkp_cluster`: the `k8c.io/cluster-backup-installed` label that KKP adds when backups are enabled is ignored. The provider planned to remove it, which would keep KKP from uninstalling Velero later.
- `kkp_ssh_key`: a `public_key` that differs from the stored key only in surrounding whitespace, such as the trailing newline of `file("id_ed25519.pub")`, no longer replaces the key after an import.

## [0.1.2] - 2026-11-24

### Added

- Resource `kkp_cluster_service_account`: a Kubernetes service account in a user cluster with cluster role bindings (e.g. `cluster-admin`) and a kubeconfig that uses its token, created through the KKP API. It works on installations that disable admin kubeconfigs.

### Fixed

- `kkp_machine_deployment`: names may contain dots (`webservice.production.example`), as in the KKP dashboard; they were rejected as invalid DNS labels.

## [0.1.1] - 2026-10-29

### Fixed

- `kkp_cluster`: the `app.kubernetes.io/managed-by` label that project portals add no longer fails the apply with "Provider produced inconsistent result after apply"; it is ignored like the labels KKP manages.
- `kkp_cluster`: `node_ports_allowed_ip_ranges` takes the value KKP picks when unset (`0.0.0.0/0`) instead of failing the apply.
- `kkp_machine_deployment`: the node labels (`system/cluster`, `system/project`) and cloud tags KKP adds are ignored, so setting `node_labels` or `tags` no longer fails the apply and the next plan no longer tries to remove them.
- `kkp_machine_deployment`: `operating_system_profile` and the OpenStack `availability_zone` take the values KKP picks when unset (e.g. `osp-ubuntu`, the datacenter's zone) instead of showing a diff on the next plan. Changing `operating_system` without a profile picks the default for the new operating system.
- `kkp_machine_deployment`: Google Cloud and DigitalOcean tags keep their configured order; KKP returns them sorted.

## [0.1.0] - 2026-10-22

### Added

- Provider configuration with bearer token authentication (`token`, `token_file` or `KKP_TOKEN`), a custom CA bundle, retries on rate limiting and gateway errors, and a default `project_id` read from service account tokens.
- Resource `kkp_project`.
- Resource `kkp_ssh_key`.
- Resource `kkp_service_account` and `kkp_service_account_token`.
- Resource `kkp_project_member`.
- Resource `kkp_cluster` for OpenStack, AWS, Azure, Google Cloud, Hetzner and DigitalOcean, with presets, user or application credentials, SSH key assignment, in-place upgrades and cleanup options on destroy.
- Resource `kkp_machine_deployment` for OpenStack, AWS, Azure, Google Cloud, Hetzner and DigitalOcean, with Amazon Linux 2 on AWS, with autoscaling bounds, taints, operating system profiles and waiting for available replicas.
- Data sources `kkp_project`, `kkp_projects`, `kkp_datacenter`, `kkp_datacenters`, `kkp_kubernetes_versions`, `kkp_cluster` and `kkp_cluster_kubeconfig`. `kkp_datacenter(s)` report the cloud region and default images.
