package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SamuAlfageme/terraform-provider-kkp/internal/kkpmock"
)

func expectAction(addr string, a plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, a)}}
}

func requested(s *kkpmock.Server, pattern string) bool {
	re := regexp.MustCompile(pattern)
	for _, r := range s.Requests() {
		if re.MatchString(r) {
			return true
		}
	}
	return false
}

func TestAccEtcdBackupConfig(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	const addr = "kkp_etcd_backup_config.b"
	cfg := func(attrs string) string {
		return providerConfig(s, s.ServiceAccountToken(project), "") + clusterConfig("1.32.5", "{}", "[]", "") + fmt.Sprintf(`
resource "kkp_etcd_backup_config" "b" {
  cluster_id = kkp_cluster.c.id
  %s
}
`, attrs)
	}
	stored := func(want map[string]any) resource.TestCheckFunc {
		return func(st *terraform.State) error {
			got := s.EtcdBackupConfigs(project, st.RootModule().Resources["kkp_cluster.c"].Primary.ID)
			if len(got) != 1 {
				return fmt.Errorf("got %d configs, want 1", len(got))
			}
			for k, v := range want {
				if fmt.Sprint(got[0][k]) != fmt.Sprint(v) {
					return fmt.Errorf("%s = %v, want %v", k, got[0][k], v)
				}
			}
			return nil
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if !requested(s, `^DELETE .*/etcdbackupconfigs/`) {
				return fmt.Errorf("the etcd backup config was not deleted")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg(`name = "nightly"
  schedule = "0 2 * * *"
  destination = "s3"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "project_id", project),
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckNoResourceAttr(addr, "keep"),
					stored(map[string]any{"schedule": "0 2 * * *", "destination": "s3", "keep": nil}),
				),
			},
			{
				Config: cfg(`name = "nightly"
  schedule = "0 2 * * *"
  keep = 7
  destination = "s3"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				Check:            stored(map[string]any{"keep": 7}),
			},
			{
				// The PATCH replaces the spec: changing the schedule must not lose the rest.
				Config: cfg(`name = "nightly"
  schedule = "@hourly"
  destination = "s3"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				Check:            stored(map[string]any{"schedule": "@hourly", "keep": 7, "destination": "s3"}),
			},
			{
				ResourceName: addr, ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: importID(addr, "project_id", "cluster_id", "id"),
			},
			{
				Config: cfg(`name = "hourly"
  schedule = "@hourly"
  destination = "s3"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
			},
		},
	})
}

func TestCronExpression(t *testing.T) {
	for _, v := range []string{"0 2 * * *", "*/5 0-6 1,15 * MON-FRI", "@daily", "@every 12h", "CRON_TZ=Europe/Zurich 0 2 * * *"} {
		if !cronExpression.MatchString(v) {
			t.Errorf("%q should be accepted", v)
		}
	}
	for _, v := range []string{"", "daily", "0 2 * *", "0 0 2 * * *", "@noon", " 0 2 * * *"} {
		if cronExpression.MatchString(v) {
			t.Errorf("%q should be rejected", v)
		}
	}
}

func TestAccBackupStorageLocation(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	const addr = "kkp_cluster_backup_storage_location.l"
	cfg := func(attrs string) string {
		return providerConfig(s, s.ServiceAccountToken(project), "") + fmt.Sprintf(`
resource "kkp_cluster_backup_storage_location" "l" {
  name          = "backups"
  access_key_id = "AKIA"
  %s
}
`, attrs)
	}
	id := "backups-" + project
	stored := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			spec, creds := s.BackupStorageLocation(project, id)
			delete(spec, "credential")
			if got := fmt.Sprint(spec, creds); got != want {
				return fmt.Errorf("KKP has\n%s\nwant\n%s", got, want)
			}
			return nil
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if spec, _ := s.BackupStorageLocation(project, id); spec != nil {
				return fmt.Errorf("the backup storage location was not deleted")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Nothing for spec.config: the provider must still send one.
				Config: cfg(`bucket = "one"
  secret_access_key = "old"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", id),
					resource.TestCheckResourceAttr(addr, "name", "backups"),
					resource.TestCheckResourceAttr(addr, "checksum_algorithm", "CRC32"),
					stored("map[config:map[checksumAlgorithm:CRC32] objectStorage:map[bucket:one] provider:aws] map[accessKeyId:AKIA secretAccessKey:old]"),
				),
			},
			{
				// The PATCH replaces the spec: a field set elsewhere and KKP's default algorithm must survive it.
				PreConfig: func() { s.SetBackupStorageLocationField(project, id, "backupSyncPeriod", "1h0m0s") },
				Config: cfg(`bucket = "two"
  region = "zrh"
  s3_url = "https://s3.example.com"
  config = { s3ForcePathStyle = "true" }
  ca_certificate = "pem"
  secret_access_key = "new"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "config.%", "1"),
					stored("map[backupSyncPeriod:1h0m0s config:map[checksumAlgorithm:CRC32 region:zrh s3ForcePathStyle:true s3Url:https://s3.example.com] "+
						"objectStorage:map[bucket:two caCert:cGVt] provider:aws] map[accessKeyId:AKIA secretAccessKey:new]"),
				),
			},
			{
				ResourceName: addr, ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc:       importID(addr, "project_id", "id"),
				ImportStateVerifyIgnore: []string{"access_key_id", "secret_access_key"},
			},
			{
				Config: cfg(`bucket = "two"
  config = { region = "zrh" }
  secret_access_key = "new"`),
				ExpectError: regexp.MustCompile(`(?s)config.*region`),
			},
			{
				Config: cfg(`bucket = "two"
  checksum_algorithm = ""
  secret_access_key = "new"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "region"),
					stored("map[backupSyncPeriod:1h0m0s config:map[checksumAlgorithm:] objectStorage:map[bucket:two] provider:aws] map[accessKeyId:AKIA secretAccessKey:new]"),
				),
			},
		},
	})
}

func TestAccClusterBackup(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	const addr = "kkp_cluster_backup_schedule.s"
	cfg := func(enabled bool, schedule string) string {
		extra := ""
		if enabled {
			extra = "backup_storage_location = kkp_cluster_backup_storage_location.l.id"
		}
		return providerConfig(s, s.ServiceAccountToken(project), "") + `
resource "kkp_cluster_backup_storage_location" "l" {
  name              = "backups"
  bucket            = "b"
  access_key_id     = "a"
  secret_access_key = "s"
}
` + clusterConfig("1.32.5", `{ env = "staging" }`, "[]", extra) + schedule
	}
	schedule := func(attrs string) string {
		return fmt.Sprintf(`
resource "kkp_cluster_backup_schedule" "s" {
  cluster_id = kkp_cluster.c.id
  name       = "nightly"
  %s
}
`, attrs)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := strings.Count(strings.Join(s.Requests(), "\n"), "/clusterbackupschedule/nightly"); n == 0 || !requested(s, `^DELETE .*/clusterbackupschedule/nightly$`) {
				return fmt.Errorf("the schedule was not deleted")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      cfg(false, schedule(`schedule = "@daily"`)),
				ExpectError: regexp.MustCompile(`Backups are not enabled on the cluster`),
			},
			{
				// Backups are enabled in place, and the schedule waits for Velero. The label KKP adds to the cluster
				// does not show up.
				Config:           cfg(true, schedule(`schedule = "0 3 * * *"`+"\n"+`ttl = "720h"`+"\n"+`included_namespaces = ["shop"]`+"\n"+`match_labels = { app = "web" }`)),
				ConfigPlanChecks: expectAction("kkp_cluster.c", plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("kkp_cluster.c", "backup_storage_location", "kkp_cluster_backup_storage_location.l", "id"),
					resource.TestCheckResourceAttr("kkp_cluster.c", "labels.%", "1"),
					resource.TestCheckResourceAttr(addr, "id", "nightly"),
					resource.TestCheckResourceAttr(addr, "ttl", "720h"),
					resource.TestCheckResourceAttr(addr, "included_namespaces.#", "1"),
					resource.TestCheckResourceAttr(addr, "match_labels.app", "web"),
					resource.TestCheckResourceAttr(addr, "default_volumes_to_fs_backup", "true"),
					resource.TestCheckResourceAttrSet(addr, "creation_timestamp"),
				),
			},
			{
				ResourceName: addr, ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: importID(addr, "project_id", "cluster_id", "id"),
				// Imports get KKP's spelling, 720h0m0s.
				ImportStateVerifyIgnore: []string{"ttl", "timeouts"},
			},
			{
				// That spelling does not replace the imported schedule.
				ResourceName: addr, ImportState: true, ImportStateKind: resource.ImportBlockWithID,
				ImportStateIdFunc: importID(addr, "project_id", "cluster_id", "id"),
			},
			{
				ResourceName: "kkp_cluster.c", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: importID("kkp_cluster.c", "project_id", "id"),
				ImportStateVerifyIgnore: []string{"openstack.username", "openstack.password", "openstack.domain", "openstack.project",
					"delete_volumes_on_destroy", "timeouts", "ssh_key_ids"},
			},
			{
				// A different duration does.
				Config:           cfg(true, schedule(`schedule = "0 3 * * *"`+"\n"+`ttl = "48h"`+"\n"+`included_namespaces = ["shop"]`+"\n"+`match_labels = { app = "web" }`)),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				Check:            resource.TestCheckResourceAttr(addr, "ttl", "48h"),
			},
			{
				Config:           cfg(true, schedule(`schedule = "@daily"`)),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				Check:            resource.TestCheckNoResourceAttr(addr, "ttl"),
			},
			{
				Config:      cfg(true, schedule(`schedule = "@daily"`+"\n"+`ttl = "30 days"`)),
				ExpectError: regexp.MustCompile(`Invalid duration`),
			},
			{
				// Disabling backups uninstalls Velero.
				Config:           cfg(false, ""),
				ConfigPlanChecks: expectAction("kkp_cluster.c", plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckNoResourceAttr("kkp_cluster.c", "backup_storage_location"),
			},
		},
	})
}

// A cluster created with backups enabled, whose Velero disappears behind the schedule's back.
func TestAccClusterBackupFromCreate(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	cfg := providerConfig(s, s.ServiceAccountToken(project), "") + `
resource "kkp_cluster_backup_schedule" "s" {
  cluster_id = kkp_cluster.c.id
  name       = "nightly"
  schedule   = "@daily"
}
`
	on := cfg + clusterConfig("1.32.5", "{}", "[]", `backup_storage_location = "elsewhere"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: on, Check: resource.TestCheckResourceAttr("kkp_cluster.c", "backup_storage_location", "elsewhere")},
			{
				PreConfig:        func() { s.DisableBackups(project) },
				Config:           on,
				ConfigPlanChecks: expectAction("kkp_cluster_backup_schedule.s", plancheck.ResourceActionCreate),
			},
		},
	})
}
