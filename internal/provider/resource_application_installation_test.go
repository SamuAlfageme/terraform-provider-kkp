package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func appConfig(version, extra string) string {
	return userClusterHCL + fmt.Sprintf(`
resource "kkp_application_installation" "cm" {
  cluster_id = kkp_cluster.c.id
  name       = "cert-manager"
  namespace  = "cert-manager"

  application = "cert-manager"
  version     = %q

  values = yamlencode({ installCRDs = true })

  reconciliation_interval = "10m"

  helm = {
    atomic  = true
    wait    = true
    timeout = "5m"
  }
  %s
}
`, version, extra)
}

func TestAccApplicationInstallation(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	cfg := providerConfig(s, s.ServiceAccountToken(project), "")
	const name = "kkp_application_installation.cm"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             deleted(s.Requests, `/api/v2/projects/[^/]+/clusters/[^/]+/applicationinstallations/cert-manager/cert-manager`),
		Steps: []resource.TestStep{
			{
				Config: cfg + appConfig("v1.16.1", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "id", "cert-manager/cert-manager"),
					resource.TestCheckResourceAttr(name, "project_id", project),
					resource.TestCheckResourceAttr(name, "target_namespace", "cert-manager"),
					resource.TestCheckResourceAttr(name, "create_namespace", "true"),
					// KKP answers "10m0s" and "5m0s"; the configured spelling stays.
					resource.TestCheckResourceAttr(name, "reconciliation_interval", "10m"),
					resource.TestCheckResourceAttr(name, "helm.timeout", "5m"),
					resource.TestCheckResourceAttr(name, "helm.atomic", "true"),
					resource.TestCheckNoResourceAttr(name, "helm.enable_dns"),
					resource.TestCheckResourceAttr(name, "values", "\"installCRDs\": true\n"),
					resource.TestCheckResourceAttr(name, "conditions.Ready", "True"),
					resource.TestCheckResourceAttrSet(name, "creation_timestamp"),
				),
			},
			{
				// An upgrade and new values are made in place.
				Config: cfg + appConfig("v1.17.2", `namespace_labels = { team = "platform" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "version", "v1.17.2"),
					resource.TestCheckResourceAttr(name, "namespace_labels.team", "platform"),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: importID(name, "project_id", "cluster_id", "namespace", "name"),
				// Imports store KKP's spelling of the durations, which the next plan takes as equal.
				ImportStateVerifyIgnore: []string{"timeouts", "reconciliation_interval", "helm.timeout"},
			},
			{
				// Another target namespace means a new installation.
				Config: cfg + appConfig("v1.17.2", `target_namespace = "certs"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(name, "target_namespace", "certs"),
			},
			{
				Config:      cfg + appConfig("v9.9.9", `target_namespace = "certs"`),
				ExpectError: regexp.MustCompile(`spec.applicationRef.version: Not found`),
			},
		},
	})
}
