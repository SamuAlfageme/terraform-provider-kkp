package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/boolvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SamuAlfageme/terraform-provider-kkp/internal/client"
)

// kkp_cluster_role_binding and kkp_role_binding add one subject (a user, a group or a service account) to the
// binding KKP manages for a role in a user cluster, like the RBAC tab of a cluster in the KKP dashboard. There is no
// update call: every change replaces the binding.

var (
	_ resource.ResourceWithImportState      = (*roleBindingResource)(nil)
	_ resource.ResourceWithImportState      = (*clusterRoleBindingResource)(nil)
	_ resource.ResourceWithConfigValidators = (*roleBindingResource)(nil)
	_ resource.ResourceWithConfigValidators = (*clusterRoleBindingResource)(nil)
)

func subjectValidators() []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(path.MatchRoot("user"), path.MatchRoot("group"), path.MatchRoot("service_account"))}
}

func (r *clusterRoleBindingResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return subjectValidators()
}

func (r *roleBindingResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return subjectValidators()
}

// bindingSubject is the part of the model shared by both resources.
type bindingSubject struct {
	ID                      types.String `tfsdk:"id"`
	ProjectID               types.String `tfsdk:"project_id"`
	ClusterID               types.String `tfsdk:"cluster_id"`
	User                    types.String `tfsdk:"user"`
	Group                   types.String `tfsdk:"group"`
	OIDCGroup               types.Bool   `tfsdk:"oidc_group"`
	ServiceAccount          types.String `tfsdk:"service_account"`
	ServiceAccountNamespace types.String `tfsdk:"service_account_namespace"`
	SubjectName             types.String `tfsdk:"subject_name"`
}

func subjectAttributes(saNote string) map[string]schema.Attribute {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	nonEmpty := stringvalidator.LengthAtLeast(1)
	return map[string]schema.Attribute{
		"project_id": projectIDAttribute(),
		"cluster_id": replaceString(true, "Cluster ID (`kkp_cluster.id`)."),
		"user": schema.StringAttribute{Optional: true, PlanModifiers: replace,
			MarkdownDescription: "Email address of the user to bind, as the cluster's OIDC sees it. Exactly one of `user`, `group` and `service_account` must be set.",
			Validators:          []validator.String{nonEmpty}},
		"group": schema.StringAttribute{Optional: true, PlanModifiers: replace, Validators: []validator.String{nonEmpty},
			MarkdownDescription: "Group to bind, e.g. an OIDC group."},
		"oidc_group": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
			PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			Validators:    []validator.Bool{boolvalidator.AlsoRequires(path.MatchRoot("group"))},
			MarkdownDescription: "Let KKP add the cluster's OIDC groups prefix (e.g. `oidc:`) to `group`, like the dashboard's OIDC group option. " +
				"`subject_name` shows the result. KKP releases without the option bind `group` as it is."},
		"service_account": schema.StringAttribute{Optional: true, PlanModifiers: replace,
			Validators:          []validator.String{nonEmpty, stringvalidator.AlsoRequires(path.MatchRoot("service_account_namespace"))},
			MarkdownDescription: "Name of a Kubernetes service account in the cluster to bind, e.g. `kkp_cluster_service_account.x.name`." + saNote},
		"service_account_namespace": schema.StringAttribute{Optional: true, PlanModifiers: replace,
			Validators:          []validator.String{nonEmpty, stringvalidator.AlsoRequires(path.MatchRoot("service_account"))},
			MarkdownDescription: "Namespace of `service_account`."},
		"subject_name": idAttribute("The subject's name in the Kubernetes binding: the user, the group with any OIDC prefix KKP added, or the service account."),
	}
}

func (m *bindingSubject) user() client.ClusterRoleUser {
	return client.ClusterRoleUser{UserEmail: m.User.ValueString(), Group: m.Group.ValueString(), OIDCGroup: m.OIDCGroup.ValueBool(),
		ServiceAccount: m.ServiceAccount.ValueString(), ServiceAccountNamespace: m.ServiceAccountNamespace.ValueString()}
}

// stored is the subject as it is in the binding, to unbind it: a prefixed group must not be prefixed again.
func (m *bindingSubject) stored() client.ClusterRoleUser {
	u := m.user()
	if u.Group != "" {
		u.Group, u.OIDCGroup = m.SubjectName.ValueString(), false
		if u.Group == "" {
			u.Group = m.Group.ValueString()
		}
	}
	return u
}

// configuredName is the subject's name as configured.
func (m *bindingSubject) configuredName() string {
	for _, v := range []types.String{m.User, m.Group, m.ServiceAccount} {
		if v.ValueString() != "" {
			return v.ValueString()
		}
	}
	return ""
}

// idSuffix is "<Kind>/<name>", with "<namespace>/<name>" for a service account.
func (m *bindingSubject) idSuffix() string {
	switch {
	case m.User.ValueString() != "":
		return client.SubjectUser + "/" + m.User.ValueString()
	case m.Group.ValueString() != "":
		return client.SubjectGroup + "/" + m.Group.ValueString()
	default:
		return client.SubjectServiceAccount + "/" + m.ServiceAccountNamespace.ValueString() + "/" + m.ServiceAccount.ValueString()
	}
}

// find returns the subject's name in subjects, or "" if it is not there. A group is the stored name, or before one
// is known the configured one, with or without a prefix.
func (m *bindingSubject) find(subjects []client.Subject) string {
	for _, s := range subjects {
		switch {
		case m.User.ValueString() != "":
			if s.Kind == client.SubjectUser && strings.EqualFold(s.Name, m.User.ValueString()) {
				return s.Name
			}
		case m.Group.ValueString() != "":
			if s.Kind != client.SubjectGroup {
				continue
			}
			if want := m.SubjectName.ValueString(); want != "" {
				if s.Name == want {
					return s.Name
				}
				continue
			}
			if s.Name == m.Group.ValueString() {
				return s.Name
			}
		default:
			if s.Kind == client.SubjectServiceAccount && s.Name == m.ServiceAccount.ValueString() && s.Namespace == m.ServiceAccountNamespace.ValueString() {
				return s.Name
			}
		}
	}
	// A group KKP prefixed, right after the bind.
	if g := m.Group.ValueString(); g != "" && m.SubjectName.ValueString() == "" && m.OIDCGroup.ValueBool() {
		for _, s := range subjects {
			if s.Kind == client.SubjectGroup && strings.HasSuffix(s.Name, g) {
				return s.Name
			}
		}
	}
	return ""
}

// importSubject sets the subject from the "<Kind>/<name>" end of an import ID.
func importSubject(ctx context.Context, rest string, resp *resource.ImportStateResponse) {
	kind, name, ok := strings.Cut(rest, "/")
	if !ok || name == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected the subject as User/<email>, Group/<name> or ServiceAccount/<namespace>/<name>, got %q", rest))
		return
	}
	set := func(attr, v string) { resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attr), v)...) }
	switch strings.ToLower(kind) {
	case "user":
		set("user", name)
	case "group":
		set("group", name)
		set("subject_name", name)
	case "serviceaccount":
		ns, sa, ok := strings.Cut(name, "/")
		if !ok || ns == "" || sa == "" || strings.Contains(sa, "/") {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected ServiceAccount/<namespace>/<name>, got %q", rest))
			return
		}
		set("service_account", sa)
		set("service_account_namespace", ns)
	default:
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("unknown subject kind %q: use User, Group or ServiceAccount", kind))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("oidc_group"), false)...)
}

func alreadyBound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "already connected")
}

func alreadyBoundDetail(resource string) string {
	return "The subject is already bound to the role, outside of this resource or by another one. Import it instead: " +
		"`terraform import " + resource + ".<name> <project_id>/<cluster_id>/<id>`."
}

// kkp_cluster_role_binding

func newClusterRoleBindingResource() resource.Resource { return &clusterRoleBindingResource{} }

type clusterRoleBindingResource struct{ base }

type clusterRoleBindingModel struct {
	bindingSubject
	ClusterRole types.String `tfsdk:"cluster_role"`
}

func (r *clusterRoleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster_role_binding"
}

func (r *clusterRoleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := subjectAttributes(" Bind a `kkp_cluster_service_account` to a cluster role either here or in its `cluster_roles`, not both.")
	attrs["id"] = idAttribute("`<cluster_role>/<kind>/<subject>`, e.g. `view/User/jane@example.com` or `edit/ServiceAccount/<namespace>/<name>`.")
	attrs["cluster_role"] = schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		MarkdownDescription: "Cluster role to bind to. KKP manages bindings for `cluster-admin`, `edit` and `view`, and for cluster roles labelled " +
			"`component=userClusterRole`; for any other the apply fails with \"the cluster role binding not found\"."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Binds a user, a group or a service account to a cluster role in a user cluster, through the KKP API like the " +
			"RBAC tab of the KKP dashboard. Each resource is one subject; KKP keeps all subjects of a role in one `ClusterRoleBinding`. " +
			"Every change replaces the binding. The cluster must be up: create it after the `kkp_cluster`.",
		Attributes: attrs,
	}
}

func (m *clusterRoleBindingModel) id() string {
	return m.ClusterRole.ValueString() + "/" + m.idSuffix()
}

func (r *clusterRoleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan clusterRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	project := r.project(plan.ProjectID, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ProjectID = types.StringValue(project)
	b, err := r.client().BindClusterRoleSubject(ctx, project, plan.ClusterID.ValueString(), plan.ClusterRole.ValueString(), plan.user())
	if alreadyBound(err) {
		resp.Diagnostics.AddError("Cannot create cluster role binding", err.Error()+"\n\n"+alreadyBoundDetail("kkp_cluster_role_binding"))
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create cluster role binding", err)
		return
	}
	plan.SubjectName = types.StringNull()
	plan.SubjectName = types.StringValue(plan.find(b.Subjects))
	if plan.SubjectName.ValueString() == "" {
		plan.SubjectName = types.StringValue(plan.configuredName())
	}
	plan.ID = types.StringValue(plan.id())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *clusterRoleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state clusterRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	bindings, err := r.client().ListClusterRoleBindings(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read cluster role bindings", err)
		return
	}
	for _, b := range bindings {
		if b.RoleRefName != state.ClusterRole.ValueString() {
			continue
		}
		if name := state.find(b.Subjects); name != "" {
			state.SubjectName = types.StringValue(name)
			state.ID = types.StringValue(state.id())
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update is never called with a change: every attribute forces replacement.
func (r *clusterRoleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan clusterRoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *clusterRoleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state clusterRoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client().UnbindClusterRole(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString(), state.ClusterRole.ValueString(), state.stored())
	if err != nil && !client.IsNotFound(err) && !strings.Contains(err.Error(), "binding not found") {
		addAPIError(&resp.Diagnostics, "Cannot delete cluster role binding", err)
	}
}

func (r *clusterRoleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	const format = "<project_id>/<cluster_id>/<cluster_role>/<User|Group|ServiceAccount>/<subject>"
	parts := strings.SplitN(req.ID, "/", 4)
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected import ID in the form %q, got %q", format, req.ID))
		return
	}
	for i, a := range []string{"project_id", "cluster_id", "cluster_role"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
	importSubject(ctx, parts[3], resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[2]+"/"+parts[3])...)
}

// kkp_role_binding

func newRoleBindingResource() resource.Resource { return &roleBindingResource{} }

type roleBindingResource struct{ base }

type roleBindingModel struct {
	bindingSubject
	Namespace types.String `tfsdk:"namespace"`
	Role      types.String `tfsdk:"role"`
}

func (r *roleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_role_binding"
}

func (r *roleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := subjectAttributes("")
	attrs["id"] = idAttribute("`<namespace>/<role>/<kind>/<subject>`, e.g. `apps/namespace-editor/Group/developers`.")
	attrs["namespace"] = schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators: dnsLabelValidators(), MarkdownDescription: "Namespace of the role. It must exist in the cluster."}
	attrs["role"] = schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		MarkdownDescription: "Role in `namespace` to bind to. KKP creates `namespace-admin`, `namespace-editor` and `namespace-viewer` in every " +
			"namespace; other roles need the label `component=userClusterRole`."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Binds a user, a group or a service account to a role in one namespace of a user cluster, through the KKP API like " +
			"the RBAC tab of the KKP dashboard. Each resource is one subject; KKP keeps all subjects of a role in one `RoleBinding` per " +
			"namespace and creates it with the first. Every change replaces the binding. The cluster must be up: create it after the `kkp_cluster`.",
		Attributes: attrs,
	}
}

func (m *roleBindingModel) id() string {
	return m.Namespace.ValueString() + "/" + m.Role.ValueString() + "/" + m.idSuffix()
}

func (r *roleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan roleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	project := r.project(plan.ProjectID, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ProjectID = types.StringValue(project)
	b, err := r.client().BindRole(ctx, project, plan.ClusterID.ValueString(), plan.Namespace.ValueString(), plan.Role.ValueString(), plan.user())
	if alreadyBound(err) {
		resp.Diagnostics.AddError("Cannot create role binding", err.Error()+"\n\n"+alreadyBoundDetail("kkp_role_binding"))
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create role binding", err)
		return
	}
	plan.SubjectName = types.StringNull()
	plan.SubjectName = types.StringValue(plan.find(b.Subjects))
	if plan.SubjectName.ValueString() == "" {
		plan.SubjectName = types.StringValue(plan.configuredName())
	}
	plan.ID = types.StringValue(plan.id())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *roleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state roleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	bindings, err := r.client().ListRoleBindings(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read role bindings", err)
		return
	}
	for _, b := range bindings {
		if b.Namespace != state.Namespace.ValueString() || b.RoleRefName != state.Role.ValueString() {
			continue
		}
		if name := state.find(b.Subjects); name != "" {
			state.SubjectName = types.StringValue(name)
			state.ID = types.StringValue(state.id())
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update is never called with a change: every attribute forces replacement.
func (r *roleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan roleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *roleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state roleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client().UnbindRole(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString(), state.Namespace.ValueString(),
		state.Role.ValueString(), state.stored())
	if err != nil && !client.IsNotFound(err) && !strings.Contains(err.Error(), "binding not found") {
		addAPIError(&resp.Diagnostics, "Cannot delete role binding", err)
	}
}

func (r *roleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	const format = "<project_id>/<cluster_id>/<namespace>/<role>/<User|Group|ServiceAccount>/<subject>"
	parts := strings.SplitN(req.ID, "/", 5)
	if len(parts) != 5 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected import ID in the form %q, got %q", format, req.ID))
		return
	}
	for i, a := range []string{"project_id", "cluster_id", "namespace", "role"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
	importSubject(ctx, parts[4], resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[2]+"/"+parts[3]+"/"+parts[4])...)
}
