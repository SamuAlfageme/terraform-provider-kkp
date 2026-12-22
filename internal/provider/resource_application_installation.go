package provider

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/SamuAlfageme/terraform-provider-kkp/internal/client"
)

var _ resource.ResourceWithImportState = (*applicationInstallationResource)(nil)

func newApplicationInstallationResource() resource.Resource {
	return &applicationInstallationResource{}
}

type applicationInstallationResource struct{ base }

type applicationInstallationModel struct {
	ID                     types.String   `tfsdk:"id"`
	ProjectID              types.String   `tfsdk:"project_id"`
	ClusterID              types.String   `tfsdk:"cluster_id"`
	Name                   types.String   `tfsdk:"name"`
	Namespace              types.String   `tfsdk:"namespace"`
	Application            types.String   `tfsdk:"application"`
	Version                types.String   `tfsdk:"version"`
	TargetNamespace        types.String   `tfsdk:"target_namespace"`
	CreateNamespace        types.Bool     `tfsdk:"create_namespace"`
	NamespaceLabels        types.Map      `tfsdk:"namespace_labels"`
	NamespaceAnnotations   types.Map      `tfsdk:"namespace_annotations"`
	Values                 types.String   `tfsdk:"values"`
	ReconciliationInterval types.String   `tfsdk:"reconciliation_interval"`
	Helm                   types.Object   `tfsdk:"helm"`
	Conditions             types.Map      `tfsdk:"conditions"`
	CreationTimestamp      types.String   `tfsdk:"creation_timestamp"`
	Timeouts               timeouts.Value `tfsdk:"timeouts"`
}

type helmModel struct {
	Atomic    types.Bool   `tfsdk:"atomic"`
	Wait      types.Bool   `tfsdk:"wait"`
	Timeout   types.String `tfsdk:"timeout"`
	EnableDNS types.Bool   `tfsdk:"enable_dns"`
}

var objectAsOptions = basetypes.ObjectAsOptions{}

var helmAttrTypes = map[string]attr.Type{"atomic": types.BoolType, "wait": types.BoolType, "timeout": types.StringType, "enable_dns": types.BoolType}

func (r *applicationInstallationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_application_installation"
}

func (r *applicationInstallationResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Installs an application from the KKP application catalog in a user cluster, as on the Applications tab of a " +
			"cluster in the KKP dashboard (an `ApplicationInstallation`). KKP deploys it with Helm; `conditions` shows how that went. Deleting " +
			"it uninstalls the application. The cluster must be up: create it after the `kkp_cluster`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("`<namespace>/<name>`."),
			"project_id": projectIDAttribute(),
			"cluster_id": replaceString(true, "Cluster ID (`kkp_cluster.id`)."),
			"name": schema.StringAttribute{Required: true, PlanModifiers: replace, Validators: dnsLabelValidators(),
				MarkdownDescription: "Name of the installation, a DNS label. It is also the Helm release name."},
			"namespace": schema.StringAttribute{Required: true, PlanModifiers: replace, Validators: dnsLabelValidators(),
				MarkdownDescription: "Namespace of the `ApplicationInstallation` object in the cluster. KKP creates it if needed."},
			"application": schema.StringAttribute{Required: true, PlanModifiers: replace, Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "Application to install: the name of an `ApplicationDefinition` of the catalog, e.g. `cert-manager`."},
			"version": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "Version of the application, one of the versions its `ApplicationDefinition` offers. Changes upgrade it in place."},
			"target_namespace": schema.StringAttribute{Optional: true, Computed: true, Validators: dnsLabelValidators(),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				MarkdownDescription: "Namespace to deploy the application into. Defaults to `namespace`."},
			"create_namespace": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "Create `target_namespace` if it does not exist. Defaults to `true`."},
			"namespace_labels": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				MarkdownDescription: "Labels for `target_namespace`."},
			"namespace_annotations": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				MarkdownDescription: "Annotations for `target_namespace`."},
			"values": schema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{keepEquivalent{sameTrimmed}},
				MarkdownDescription: "Helm values as YAML, e.g. `yamlencode({ installCRDs = true })`, merged over the defaults of the " +
					"`ApplicationDefinition`. Comments are kept."},
			"reconciliation_interval": schema.StringAttribute{Optional: true, Validators: []validator.String{durationValidator{}},
				PlanModifiers:       []planmodifier.String{keepEquivalent{sameDuration}},
				MarkdownDescription: "How often KKP redeploys the application to undo changes made in the cluster, e.g. `1h`. By default it only deploys on changes."},
			"helm": schema.SingleNestedAttribute{Optional: true, MarkdownDescription: "Helm options for the deployment.",
				Attributes: map[string]schema.Attribute{
					"atomic": schema.BoolAttribute{Optional: true,
						MarkdownDescription: "Roll back a failed install or upgrade (`helm --atomic`). Needs `wait` and `timeout`."},
					"wait": schema.BoolAttribute{Optional: true,
						MarkdownDescription: "Wait until the application's pods, services and volumes are ready (`helm --wait`)."},
					"timeout": schema.StringAttribute{Optional: true, Validators: []validator.String{durationValidator{}},
						PlanModifiers:       []planmodifier.String{keepEquivalent{sameDuration}},
						MarkdownDescription: "How long Helm waits, e.g. `5m`."},
					"enable_dns": schema.BoolAttribute{Optional: true,
						MarkdownDescription: "Allow DNS lookups when rendering the chart (`helm --enable-dns`)."},
				}},
			"conditions": schema.MapAttribute{Computed: true, ElementType: types.StringType,
				MarkdownDescription: "Status of each condition KKP reports, e.g. `{ ManifestsRetrieved = \"True\", Ready = \"True\" }`."},
			"creation_timestamp": idAttribute(""),
			"timeouts":           timeouts.Attributes(ctx, timeouts.Opts{Delete: true}),
		},
	}
}

func (m *applicationInstallationModel) body(ctx context.Context, diags *diagsT) client.ApplicationInstallation {
	target := m.TargetNamespace.ValueString()
	if !known(m.TargetNamespace) || target == "" {
		target = m.Namespace.ValueString()
	}
	spec := client.ApplicationInstallationSpec{
		Namespace: client.AppNamespaceSpec{Name: target, Create: m.CreateNamespace.ValueBool(),
			Labels: goMap(ctx, m.NamespaceLabels, diags), Annotations: goMap(ctx, m.NamespaceAnnotations, diags)},
		ApplicationRef:         client.ApplicationRef{Name: m.Application.ValueString(), Version: m.Version.ValueString()},
		ReconciliationInterval: m.ReconciliationInterval.ValueString(),
		ValuesBlock:            m.Values.ValueString(),
	}
	if known(m.Helm) {
		var h helmModel
		diags.Append(m.Helm.As(ctx, &h, objectAsOptions)...)
		spec.DeployOptions = &client.DeployOptions{Helm: &client.HelmDeployOptions{Atomic: h.Atomic.ValueBool(), Wait: h.Wait.ValueBool(),
			Timeout: h.Timeout.ValueString(), EnableDNS: h.EnableDNS.ValueBool()}}
	}
	return client.ApplicationInstallation{Name: m.Name.ValueString(), Namespace: m.Namespace.ValueString(), Spec: spec}
}

// keepDuration returns got, or the prior value when it is the same duration ("10m" for KKP's "10m0s"). A zero
// duration is null.
func keepDuration(got string, prior types.String) types.String {
	d, err := time.ParseDuration(got)
	if got == "" || (err == nil && d == 0) {
		return types.StringNull()
	}
	if known(prior) && sameDuration(prior.ValueString(), got) {
		return prior
	}
	return types.StringValue(got)
}

// keepBool returns v, or null when v is false and the prior value was null: KKP cannot tell unset from false.
func keepBool(v bool, prior types.Bool) types.Bool {
	if !v && !known(prior) {
		return types.BoolNull()
	}
	return types.BoolValue(v)
}

func (m *applicationInstallationModel) fill(ctx context.Context, a *client.ApplicationInstallation, diags *diagsT) {
	m.ID = types.StringValue(a.Namespace + "/" + a.Name)
	m.Name, m.Namespace = types.StringValue(a.Name), types.StringValue(a.Namespace)
	s := a.Spec
	m.Application, m.Version = types.StringValue(s.ApplicationRef.Name), types.StringValue(s.ApplicationRef.Version)
	m.TargetNamespace = types.StringValue(s.Namespace.Name)
	m.CreateNamespace = types.BoolValue(s.Namespace.Create)
	m.NamespaceLabels = mapKeep(s.Namespace.Labels, m.NamespaceLabels)
	m.NamespaceAnnotations = mapKeep(s.Namespace.Annotations, m.NamespaceAnnotations)
	if !known(m.Values) || !sameTrimmed(m.Values.ValueString(), s.ValuesBlock) {
		m.Values = strOrNull(s.ValuesBlock)
	}
	m.ReconciliationInterval = keepDuration(s.ReconciliationInterval, m.ReconciliationInterval)

	var prior helmModel
	if known(m.Helm) {
		diags.Append(m.Helm.As(ctx, &prior, objectAsOptions)...)
	}
	h := (*client.HelmDeployOptions)(nil)
	if s.DeployOptions != nil {
		h = s.DeployOptions.Helm
	}
	if h == nil || (*h == client.HelmDeployOptions{} && !known(m.Helm)) {
		m.Helm = types.ObjectNull(helmAttrTypes)
	} else {
		v, d := types.ObjectValueFrom(ctx, helmAttrTypes, helmModel{
			Atomic: keepBool(h.Atomic, prior.Atomic), Wait: keepBool(h.Wait, prior.Wait), EnableDNS: keepBool(h.EnableDNS, prior.EnableDNS),
			Timeout: keepDuration(h.Timeout, prior.Timeout),
		})
		diags.Append(d...)
		m.Helm = v
	}

	conds := map[string]attr.Value{}
	if a.Status != nil {
		for _, c := range a.Status.Conditions {
			conds[c.Type] = types.StringValue(c.Status)
		}
	}
	m.Conditions = types.MapValueMust(types.StringType, conds)
	m.CreationTimestamp = strOrNull(a.CreationTimestamp)
}

func (r *applicationInstallationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan applicationInstallationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	project := r.project(plan.ProjectID, &resp.Diagnostics)
	body := plan.body(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().CreateApplicationInstallation(ctx, project, plan.ClusterID.ValueString(), body)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot install application", err)
		return
	}
	plan.ProjectID = types.StringValue(project)
	plan.fill(ctx, a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *applicationInstallationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state applicationInstallationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().GetApplicationInstallation(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString(),
		state.Namespace.ValueString(), state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read application installation", err)
		return
	}
	state.fill(ctx, a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *applicationInstallationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan applicationInstallationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	body := plan.body(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().UpdateApplicationInstallation(ctx, plan.ProjectID.ValueString(), plan.ClusterID.ValueString(), body)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update application installation", err)
		return
	}
	plan.fill(ctx, a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *applicationInstallationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state applicationInstallationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, 15*time.Minute)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	project, clusterID, ns, name := state.ProjectID.ValueString(), state.ClusterID.ValueString(), state.Namespace.ValueString(), state.Name.ValueString()
	if err := r.client().DeleteApplicationInstallation(ctx, project, clusterID, ns, name); err != nil {
		if !client.IsNotFound(err) {
			addAPIError(&resp.Diagnostics, "Cannot delete application installation", err)
		}
		return
	}
	err := waitGone(ctx, "application installation", func() error {
		_, err := r.client().GetApplicationInstallation(ctx, project, clusterID, ns, name)
		return err
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Application was not uninstalled", err)
	}
}

func (r *applicationInstallationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 4, "<project_id>/<cluster_id>/<namespace>/<name>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	for i, a := range []string{"project_id", "cluster_id", "namespace", "name"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
}
