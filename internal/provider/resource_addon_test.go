package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func addonConfig(name, attrs string) string {
	return userClusterHCL + fmt.Sprintf(`
resource "kkp_addon" "a" {
  cluster_id = kkp_cluster.c.id
  name       = %q
  %s
}
`, name, attrs)
}

// deleted checks that the provider asked KKP to delete something and then saw it gone.
func deleted(requests func() []string, path string) func(*terraform.State) error {
	return func(*terraform.State) error {
		reqs := requests()
		del := slices.IndexFunc(reqs, regexp.MustCompile(`^DELETE `+path+`$`).MatchString)
		if del < 0 {
			return fmt.Errorf("%s was not deleted", path)
		}
		if !slices.ContainsFunc(reqs[del+1:], regexp.MustCompile(`^GET `+path+`$`).MatchString) {
			return fmt.Errorf("the provider did not wait for %s to be gone", path)
		}
		return nil
	}
}

func TestAccAddon(t *testing.T) {
	s := newMock(t)
	project := s.AddProject("platform")
	cfg := providerConfig(s, s.ServiceAccountToken(project), "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             deleted(s.Requests, `/api/v2/projects/[^/]+/clusters/[^/]+/addons/node-exporter`),
		Steps: []resource.TestStep{
			{
				Config: cfg + addonConfig("node-exporter", `variables = jsonencode({ scrapeInterval = "30s", replicas = 1 })`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kkp_addon.a", "id", "node-exporter"),
					resource.TestCheckResourceAttr("kkp_addon.a", "project_id", project),
					resource.TestCheckResourceAttr("kkp_addon.a", "continuously_reconcile", "false"),
					resource.TestCheckResourceAttr("kkp_addon.a", "is_default", "false"),
					resource.TestCheckResourceAttr("kkp_addon.a", "variables", `{"replicas":1,"scrapeInterval":"30s"}`),
					resource.TestCheckResourceAttrSet("kkp_addon.a", "creation_timestamp"),
				),
			},
			{
				// The same variables spelled differently are no change.
				Config:   cfg + addonConfig("node-exporter", `variables = "{ \"scrapeInterval\": \"30s\", \"replicas\": 1 }"`),
				PlanOnly: true,
			},
			{
				Config: cfg + addonConfig("node-exporter", `
  variables              = jsonencode({ scrapeInterval = "1m" })
  continuously_reconcile = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kkp_addon.a", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kkp_addon.a", "variables", `{"scrapeInterval":"1m"}`),
					resource.TestCheckResourceAttr("kkp_addon.a", "continuously_reconcile", "true"),
				),
			},
			{
				ResourceName:            "kkp_addon.a",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateIdFunc:       importID("kkp_addon.a", "project_id", "cluster_id", "id"),
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				// KKP replaces the variables: dropping them clears them.
				Config: cfg + addonConfig("node-exporter", ""),
				Check:  resource.TestCheckNoResourceAttr("kkp_addon.a", "variables"),
			},
			{
				Config:      cfg + addonConfig("node-exporter", `variables = jsonencode(["not", "an", "object"])`),
				ExpectError: regexp.MustCompile(`must be a JSON object`),
			},
			{
				// A project service account can only install the addons the KKP admin made accessible.
				Config: cfg + addonConfig("node-exporter", "") + `
resource "kkp_addon" "kubevirt" {
  cluster_id = kkp_cluster.c.id
  name       = "kubevirt"
}
`,
				ExpectError: regexp.MustCompile(`addon not accessible`),
			},
		},
	})
}
