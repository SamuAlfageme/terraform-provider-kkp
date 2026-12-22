package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SamuAlfageme/terraform-provider-kkp/internal/kkpmock"
)

// userClusterHCL is a cluster for resources that live in a user cluster.
const userClusterHCL = `
resource "kkp_cluster" "c" {
  name       = "canary"
  datacenter = "os-zurich"
  version    = "1.32.5"

  openstack = {
    username = "svc-kkp"
    password = "s3cret"
    domain   = "Default"
    project  = "kkp-staging"
  }
}
`

func roleBindingConfig(userRole, extra string) string {
	return userClusterHCL + fmt.Sprintf(`
resource "kkp_cluster_role_binding" "jane" {
  cluster_id   = kkp_cluster.c.id
  cluster_role = %q
  user         = "Jane@example.com"
}

resource "kkp_cluster_role_binding" "devs" {
  cluster_id   = kkp_cluster.c.id
  cluster_role = "edit"
  group        = "devs"
  oidc_group   = true
}

resource "kkp_role_binding" "devs" {
  cluster_id = kkp_cluster.c.id
  namespace  = "default"
  role       = "namespace-editor"
  group      = "devs"
}

resource "kkp_role_binding" "ci" {
  cluster_id                = kkp_cluster.c.id
  namespace                 = "default"
  role                      = "namespace-admin"
  service_account           = "ci"
  service_account_namespace = "kube-system"
}
%s`, userRole, extra)
}

// checkSubjects compares the subjects the fake KKP has bound to a cluster role, or to a role when namespace is set.
func checkSubjects(s *kkpmock.Server, namespace, role string, want ...string) resource.TestCheckFunc {
	return func(st *terraform.State) error {
		r := st.RootModule().Resources["kkp_cluster.c"].Primary.Attributes
		got := s.ClusterRoleSubjects(r["project_id"], r["id"], namespace, role)
		if !slices.Equal(got, want) {
			return fmt.Errorf("%s/%s binds %v, want %v", namespace, role, got, want)
		}
		return nil
	}
}

func TestAccRoleBindings(t *testing.T) {
	s := newMock(t)
	s.OIDCGroupsPrefix = "oidc:"
	project := s.AddProject("platform")
	cfg := providerConfig(s, s.ServiceAccountToken(project), "")
	var clusterID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			for _, b := range [][2]string{{"", "view"}, {"", "edit"}, {"default", "namespace-editor"}, {"default", "namespace-admin"}} {
				if got := s.ClusterRoleSubjects(project, clusterID, b[0], b[1]); len(got) > 0 {
					return fmt.Errorf("%s/%s still binds %v", b[0], b[1], got)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Exactly one subject; a service account needs its namespace.
				Config: cfg + userClusterHCL + `
resource "kkp_cluster_role_binding" "bad" {
  cluster_id      = kkp_cluster.c.id
  cluster_role    = "view"
  user            = "jane@example.com"
  service_account = "ci"
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Combination.*user.*group.*service_account`),
			},
			{
				Config: cfg + roleBindingConfig("view", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(st *terraform.State) error {
						clusterID = st.RootModule().Resources["kkp_cluster.c"].Primary.ID
						return nil
					},
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.jane", "id", "view/User/Jane@example.com"),
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.jane", "project_id", project),
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.jane", "subject_name", "Jane@example.com"),
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.jane", "oidc_group", "false"),
					// KKP added the cluster's OIDC groups prefix.
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.devs", "id", "edit/Group/devs"),
					resource.TestCheckResourceAttr("kkp_cluster_role_binding.devs", "subject_name", "oidc:devs"),
					resource.TestCheckResourceAttr("kkp_role_binding.devs", "id", "default/namespace-editor/Group/devs"),
					resource.TestCheckResourceAttr("kkp_role_binding.devs", "subject_name", "devs"),
					resource.TestCheckResourceAttr("kkp_role_binding.ci", "id", "default/namespace-admin/ServiceAccount/kube-system/ci"),
					checkSubjects(s, "", "view", "User:jane@example.com"),
					checkSubjects(s, "", "edit", "Group:oidc:devs"),
					checkSubjects(s, "default", "namespace-editor", "Group:devs"),
					checkSubjects(s, "default", "namespace-admin", "ServiceAccount:kube-system/ci"),
				),
			},
			{
				// There is no update call: a new role replaces the binding.
				Config: cfg + roleBindingConfig("edit", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kkp_cluster_role_binding.jane", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("kkp_cluster_role_binding.devs", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSubjects(s, "", "view"),
					checkSubjects(s, "", "edit", "Group:oidc:devs", "User:jane@example.com"),
				),
			},
			{
				ResourceName:      "kkp_cluster_role_binding.jane",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: importID("kkp_cluster_role_binding.jane", "project_id", "cluster_id", "id"),
			},
			{
				ResourceName:      "kkp_role_binding.devs",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: importID("kkp_role_binding.devs", "project_id", "cluster_id", "id"),
			},
			{
				ResourceName:      "kkp_role_binding.ci",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: importID("kkp_role_binding.ci", "project_id", "cluster_id", "id"),
			},
			{
				// A subject removed outside of Terraform is bound again.
				PreConfig:          func() { s.RemoveBindingSubject(project, clusterID, "default", "namespace-editor", "Group:devs") },
				Config:             cfg + roleBindingConfig("edit", ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg + roleBindingConfig("edit", ""),
				Check:  checkSubjects(s, "default", "namespace-editor", "Group:devs"),
			},
			{
				Config: cfg + roleBindingConfig("edit", `
resource "kkp_cluster_role_binding" "admin" {
  cluster_id   = kkp_cluster.c.id
  cluster_role = "admin"
  user         = "jane@example.com"
}
`),
				ExpectError: regexp.MustCompile(`the cluster role binding not found`),
			},
			{
				Config: cfg + roleBindingConfig("edit", `
resource "kkp_role_binding" "missing" {
  cluster_id = kkp_cluster.c.id
  namespace  = "apps"
  role       = "namespace-viewer"
  user       = "jane@example.com"
}
`),
				ExpectError: regexp.MustCompile(`"namespace-viewer" not found`),
			},
			{
				// Binding a subject twice is refused; import it instead.
				Config: cfg + roleBindingConfig("edit", `
resource "kkp_role_binding" "again" {
  cluster_id                = kkp_cluster.c.id
  namespace                 = "default"
  role                      = "namespace-admin"
  service_account           = "ci"
  service_account_namespace = "kube-system"
}
`),
				ExpectError: regexp.MustCompile(`(?s)already connected.*Import it instead`),
			},
		},
	})
}
