package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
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

var _ resource.ResourceWithImportState = (*addonResource)(nil)

func newAddonResource() resource.Resource { return &addonResource{} }

type addonResource struct{ base }

type addonModel struct {
	ID                    types.String   `tfsdk:"id"`
	ProjectID             types.String   `tfsdk:"project_id"`
	ClusterID             types.String   `tfsdk:"cluster_id"`
	Name                  types.String   `tfsdk:"name"`
	Variables             types.String   `tfsdk:"variables"`
	ContinuouslyReconcile types.Bool     `tfsdk:"continuously_reconcile"`
	IsDefault             types.Bool     `tfsdk:"is_default"`
	CreationTimestamp     types.String   `tfsdk:"creation_timestamp"`
	Timeouts              timeouts.Value `tfsdk:"timeouts"`
}

// jsonObjectValidator accepts a JSON object, as jsonencode({...}) gives.
type jsonObjectValidator struct{}

func (jsonObjectValidator) Description(context.Context) string {
	return "must be a JSON object, e.g. jsonencode({ key = \"value\" })"
}
func (v jsonObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v jsonObjectValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(req.ConfigValue.ValueString()), &m); err != nil || m == nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON object", fmt.Sprintf("The value %s.", v.Description(ctx)))
	}
}

func sameJSON(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

func (r *addonResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_addon"
}

func (r *addonResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An addon installed in a user cluster, as on the Addons tab of a cluster in the KKP dashboard. Users who are not " +
			"KKP admins can only install the addons that the KKP admin made accessible (e.g. `cluster-autoscaler`, `node-exporter`). " +
			"Deleting it removes the addon's objects from the cluster. The cluster must be up: create it after the `kkp_cluster`.",
		Attributes: map[string]schema.Attribute{
			"id":         idAttribute("The addon's name."),
			"project_id": projectIDAttribute(),
			"cluster_id": replaceString(true, "Cluster ID (`kkp_cluster.id`)."),
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Addon to install, e.g. `cluster-autoscaler`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: dnsLabelValidators()},
			"variables": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Values for the addon's templates as a JSON object, e.g. `jsonencode({ minReplicas = 1 })`. The KKP dashboard " +
					"shows the form that the addon's `AddonConfig` defines. Changes are made in place and replace all variables.",
				PlanModifiers: []planmodifier.String{keepEquivalent{sameJSON}}, Validators: []validator.String{jsonObjectValidator{}}},
			"continuously_reconcile": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Make KKP undo changes made to the addon's objects in the cluster. Defaults to `false`."},
			"is_default": schema.BoolAttribute{Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "Whether KKP installs the addon in every cluster. KKP puts a default addon back after it is deleted."},
			"creation_timestamp": idAttribute(""),
			"timeouts":           timeouts.Attributes(ctx, timeouts.Opts{Delete: true}),
		},
	}
}

func (m *addonModel) spec(diags *diagsT) client.AddonSpec {
	spec := client.AddonSpec{ContinuouslyReconcile: m.ContinuouslyReconcile.ValueBool()}
	if known(m.Variables) {
		if err := json.Unmarshal([]byte(m.Variables.ValueString()), &spec.Variables); err != nil {
			diags.AddError("Invalid variables", err.Error())
		}
	}
	return spec
}

func (m *addonModel) fill(a *client.Addon, diags *diagsT) {
	m.ID, m.Name = types.StringValue(a.Name), types.StringValue(a.Name)
	m.ContinuouslyReconcile = types.BoolValue(a.Spec.ContinuouslyReconcile)
	m.IsDefault = types.BoolValue(a.Spec.IsDefault)
	m.CreationTimestamp = strOrNull(a.CreationTimestamp)
	if len(a.Spec.Variables) == 0 {
		// Keep `variables = jsonencode({})` from state rather than flip it to null.
		if !known(m.Variables) || !sameJSON(m.Variables.ValueString(), "{}") {
			m.Variables = types.StringNull()
		}
		return
	}
	raw, err := json.Marshal(a.Spec.Variables)
	if err != nil {
		diags.AddError("Cannot encode addon variables", err.Error())
		return
	}
	if !known(m.Variables) || !sameJSON(m.Variables.ValueString(), string(raw)) {
		m.Variables = types.StringValue(string(raw))
	}
}

func (r *addonResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan addonModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	project := r.project(plan.ProjectID, &resp.Diagnostics)
	spec := plan.spec(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().CreateAddon(ctx, project, plan.ClusterID.ValueString(), plan.Name.ValueString(), spec)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot install addon", err)
		return
	}
	plan.ProjectID = types.StringValue(project)
	plan.fill(a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *addonResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state addonModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().GetAddon(ctx, state.ProjectID.ValueString(), state.ClusterID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read addon", err)
		return
	}
	state.fill(a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *addonResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan addonModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	spec := plan.spec(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client().PatchAddon(ctx, plan.ProjectID.ValueString(), plan.ClusterID.ValueString(), plan.ID.ValueString(), spec)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update addon", err)
		return
	}
	plan.fill(a, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *addonResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state addonModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	project, clusterID, name := state.ProjectID.ValueString(), state.ClusterID.ValueString(), state.ID.ValueString()
	if err := r.client().DeleteAddon(ctx, project, clusterID, name); err != nil {
		if !client.IsNotFound(err) {
			addAPIError(&resp.Diagnostics, "Cannot delete addon", err)
		}
		return
	}
	err := waitGone(ctx, "addon", func() error {
		_, err := r.client().GetAddon(ctx, project, clusterID, name)
		return err
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Addon was not deleted", err)
	}
}

func (r *addonResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importClusterChild(ctx, req, resp, "id")
}
