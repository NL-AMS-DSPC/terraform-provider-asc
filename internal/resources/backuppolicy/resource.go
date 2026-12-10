// Package backuppolicy implements the asc_backup_policy resource.
package backuppolicy

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/nl-ams-dspc/terraform-provider-asc/internal/client"
)

var (
	_ resource.Resource                   = &Resource{}
	_ resource.ResourceWithConfigure      = &Resource{}
	_ resource.ResourceWithImportState    = &Resource{}
	_ resource.ResourceWithModifyPlan     = &Resource{}
	_ resource.ResourceWithValidateConfig = &Resource{}
)

const (
	stateDraft    = "draft"
	stateActive   = "active"
	stateDisabled = "disabled"

	defaultOperator    = "AND"
	defaultOnUnmatch   = "keep"
	defaultTemplateRef = "DefaultPolicyTemplate"

	maxLength = 253
)

// allowedStateChanges lists the state a policy may move to from each state. Staying in the
// same state is always allowed.
var allowedStateChanges = map[string][]string{
	stateDraft:    {stateActive},
	stateActive:   {stateDisabled},
	stateDisabled: {stateActive},
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type resourceClient interface {
	CreatePolicy(context.Context, client.CreatePolicyRequest) (client.Policy, error)
	GetPolicy(context.Context, string) (client.Policy, error)
	UpdatePolicy(context.Context, string, client.UpdatePolicyRequest) (client.Policy, error)
	DeletePolicy(context.Context, string) error
}

type Resource struct {
	client resourceClient
}

// Model is the Terraform state of a backup policy.
type Model struct {
	ID            types.String `tfsdk:"id"`
	URN           types.String `tfsdk:"urn"`
	TenantID      types.String `tfsdk:"tenant_id"`
	SchemaVersion types.String `tfsdk:"schema_version"`
	Name          types.String `tfsdk:"name"`
	DisplayName   types.String `tfsdk:"display_name"`
	OwnerSubject  types.String `tfsdk:"owner_subject"`
	State         types.String `tfsdk:"state"`
	OnUnmatch     types.String `tfsdk:"on_unmatch"`
	Rule          *RuleModel   `tfsdk:"rule"`
	Target        *TargetModel `tfsdk:"target"`
	CreatedAt     types.String `tfsdk:"created_at"`
	UpdatedAt     types.String `tfsdk:"updated_at"`
}

type RuleModel struct {
	Operator   types.String     `tfsdk:"operator"`
	Conditions []ConditionModel `tfsdk:"conditions"`
}

type ConditionModel struct {
	Field  types.String   `tfsdk:"field"`
	Op     types.String   `tfsdk:"op"`
	Key    types.String   `tfsdk:"key"`
	Values []types.String `tfsdk:"values"`
}

type TargetModel struct {
	Vault       types.String `tfsdk:"vault"`
	TemplateRef types.String `tfsdk:"template_ref"`
}

func NewResource() resource.Resource { return &Resource{} }

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_backup_policy"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepString := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		Description: "Manages an ASC backup policy: a rule that selects resources and the vault their backups go to. " +
			"Every attribute updates the policy in place.",
		Attributes: map[string]schema.Attribute{
			"id":             schema.StringAttribute{Description: "UUID of the policy.", Computed: true, PlanModifiers: keepString},
			"urn":            schema.StringAttribute{Description: "URN of the policy.", Computed: true, PlanModifiers: keepString},
			"tenant_id":      schema.StringAttribute{Description: "Identifier of the tenant that owns the policy.", Computed: true, PlanModifiers: keepString},
			"schema_version": schema.StringAttribute{Description: "Version of the policy schema.", Computed: true, PlanModifiers: keepString},
			"name": schema.StringAttribute{
				Description: "Name of the policy, 1 to 253 characters and unique among the tenant's policies. Changing it renames the policy in place.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, maxLength)},
			},
			"display_name": schema.StringAttribute{
				Description: "Human readable name of the policy, 1 to 253 characters.",
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, maxLength)},
			},
			"owner_subject": schema.StringAttribute{
				Description: "Subject that owns the policy, 1 to 253 characters.",
				Optional:    true,
				Validators:  []validator.String{stringvalidator.LengthBetween(1, maxLength)},
			},
			"state": schema.StringAttribute{
				Description: "Lifecycle state of the policy: draft, active or disabled. A new policy is a draft; set active to " +
					"activate it right after it is created. A policy can move from draft to active, from active to disabled and " +
					"from disabled to active; any other change is refused at plan time. When not set, the state the policy has is kept.",
				Optional: true, Computed: true, PlanModifiers: keepString,
				Validators: []validator.String{stringvalidator.OneOf(stateDraft, stateActive, stateDisabled)},
			},
			"on_unmatch": schema.StringAttribute{
				Description: "What to do with backups of resources that stop matching the rule: keep or delete. Defaults to keep.",
				Optional:    true, Computed: true, Default: stringdefault.StaticString(defaultOnUnmatch),
				Validators: []validator.String{stringvalidator.OneOf("keep", "delete")},
			},
			"rule": schema.SingleNestedAttribute{
				Description: "Rule that selects the resources the policy applies to. Changing it updates the policy in place.",
				Required:    true,
				Attributes: map[string]schema.Attribute{
					"operator": schema.StringAttribute{
						Description: "How the conditions combine: AND or OR. Defaults to AND.",
						Optional:    true, Computed: true, Default: stringdefault.StaticString(defaultOperator),
						Validators: []validator.String{stringvalidator.OneOf("AND", "OR")},
					},
					"conditions": schema.ListNestedAttribute{
						Description: "Conditions of the rule, at least one. Their order is kept as written.",
						Required:    true,
						Validators:  []validator.List{listvalidator.SizeAtLeast(1)},
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"field": schema.StringAttribute{
								Description: "What the condition tests: type (the kind of resource) or tag.",
								Required:    true,
								Validators:  []validator.String{stringvalidator.OneOf("type", "tag")},
							},
							"op": schema.StringAttribute{
								Description: "eq takes exactly one value; in takes one or more.",
								Required:    true,
								Validators:  []validator.String{stringvalidator.OneOf("eq", "in")},
							},
							"key": schema.StringAttribute{
								Description: "Name of the tag to test. Required when field is tag; leave it out when field is type.",
								Optional:    true,
							},
							"values": schema.ListAttribute{
								Description: "Values to match, at least one of 1 to 253 characters. A type condition accepts vm, db and file. Their order is kept as written.",
								Required:    true,
								ElementType: types.StringType,
								Validators: []validator.List{
									listvalidator.SizeAtLeast(1),
									listvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, maxLength)),
								},
							},
						}},
					},
				},
			},
			"target": schema.SingleNestedAttribute{
				Description: "Where the backups of the policy go. Changing it updates the policy in place.",
				Required:    true,
				Attributes: map[string]schema.Attribute{
					"vault": schema.StringAttribute{
						Description: "Vault that receives the backups.",
						Required:    true,
						Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"template_ref": schema.StringAttribute{
						Description: "Backup template to use. The service accepts only DefaultPolicyTemplate, which is the default.",
						Optional:    true, Computed: true, Default: stringdefault.StaticString(defaultTemplateRef),
					},
				},
			},
			"created_at": schema.StringAttribute{Description: "Time the policy was created, RFC 3339.", Computed: true, PlanModifiers: keepString},
			"updated_at": schema.StringAttribute{Description: "Time the policy was last updated, RFC 3339.", Computed: true},
		},
	}
}

func (r *Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	runtime, ok := req.ProviderData.(*client.Runtime)
	if !ok {
		resp.Diagnostics.AddError("Unexpected resource configuration", fmt.Sprintf("Expected *client.Runtime, got %T.", req.ProviderData))
		return
	}
	r.client = runtime
}

// ValidateConfig checks the conditions the way the service does, so an invalid rule fails at
// plan time. Values that are not known yet are checked when they are.
func (r *Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var conditions types.List
	if diags := req.Config.GetAttribute(ctx, path.Root("rule").AtName("conditions"), &conditions); diags.HasError() ||
		conditions.IsNull() || conditions.IsUnknown() {
		return
	}
	var elements []types.Object
	if diags := conditions.ElementsAs(ctx, &elements, false); diags.HasError() {
		return
	}
	for i, element := range elements {
		if element.IsNull() || element.IsUnknown() {
			continue
		}
		var condition ConditionModel
		if diags := element.As(ctx, &condition, basetypes.ObjectAsOptions{}); diags.HasError() {
			continue
		}
		at := path.Root("rule").AtName("conditions").AtListIndex(i)
		validateCondition(condition, at, &resp.Diagnostics)
	}
}

func validateCondition(condition ConditionModel, at path.Path, diags *diag.Diagnostics) {
	if condition.Op.ValueString() == "eq" && !condition.Op.IsUnknown() && len(condition.Values) != 1 {
		if !hasUnknownValue(condition) {
			diags.AddAttributeError(at.AtName("values"), "Invalid values",
				fmt.Sprintf("A condition with op eq takes exactly one value, got %d. Use op in for several values.", len(condition.Values)))
		}
	}
	if condition.Field.IsUnknown() {
		return
	}
	switch condition.Field.ValueString() {
	case "type":
		if !condition.Key.IsNull() && !condition.Key.IsUnknown() {
			diags.AddAttributeError(at.AtName("key"), "Invalid key", "A condition with field type takes no key; leave key out.")
		}
		for _, value := range condition.Values {
			if value.IsUnknown() || value.IsNull() {
				continue
			}
			switch value.ValueString() {
			case "vm", "db", "file":
			default:
				diags.AddAttributeError(at.AtName("values"), "Invalid value",
					fmt.Sprintf("A condition with field type accepts the values vm, db and file, got %q.", value.ValueString()))
			}
		}
	case "tag":
		if !condition.Key.IsUnknown() && strings.TrimSpace(condition.Key.ValueString()) == "" {
			diags.AddAttributeError(at.AtName("key"), "Missing key", "A condition with field tag needs key, the name of the tag, and it must not be blank.")
		}
	}
}

func hasUnknownValue(condition ConditionModel) bool {
	for _, value := range condition.Values {
		if value.IsUnknown() {
			return true
		}
	}
	return false
}

// ModifyPlan refuses a state change the service refuses, so it fails at plan time instead of
// with a 409 during apply. The policy is never replaced or walked through another state.
func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var planned types.String
	if diags := req.Plan.GetAttribute(ctx, path.Root("state"), &planned); diags.HasError() || planned.IsUnknown() || planned.IsNull() {
		return
	}

	if req.State.Raw.IsNull() {
		if planned.ValueString() == stateDisabled {
			resp.Diagnostics.AddAttributeError(path.Root("state"), "Invalid state for a new policy",
				"A new policy starts as a draft, and a draft cannot be disabled. Set state to draft or active, then disable it in a later apply.")
		}
		return
	}

	var current types.String
	if diags := req.State.GetAttribute(ctx, path.Root("state"), &current); diags.HasError() || current.IsUnknown() || current.IsNull() {
		return
	}
	from, to := current.ValueString(), planned.ValueString()
	if from == to {
		return
	}
	for _, allowed := range allowedStateChanges[from] {
		if allowed == to {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(path.Root("state"), "State change not allowed",
		fmt.Sprintf("A backup policy cannot move from %s to %s. Allowed changes are draft to active, active to disabled and disabled to active.", from, to))
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreatePolicy(ctx, client.CreatePolicyRequest{
		Name:         plan.Name.ValueString(),
		DisplayName:  plan.DisplayName.ValueString(),
		OwnerSubject: plan.OwnerSubject.ValueString(),
		Rule:         ruleToClient(plan.Rule),
		Target:       targetToClient(plan.Target),
		OnUnmatch:    plan.OnUnmatch.ValueString(),
	})
	if errors.Is(err, client.ErrResourceConflict) {
		resp.Diagnostics.AddError("Backup policy name already taken",
			fmt.Sprintf("A backup policy named %q already exists. To manage the existing policy, import it by its id: terraform import asc_backup_policy.<name> <policy id>.", plan.Name.ValueString()))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error creating backup policy", err.Error())
		return
	}

	policy := created
	var activateErr error
	if want := plan.State.ValueString(); want != "" && !plan.State.IsUnknown() && want != created.State {
		policy, activateErr = r.client.UpdatePolicy(ctx, created.ID, client.UpdatePolicyRequest{State: &want})
		if activateErr != nil {
			policy = created
		}
	}
	// The policy exists even when activating it failed: keep it in state so Terraform can
	// retry or replace it instead of leaving it behind.
	setFromPolicy(&plan, policy)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if activateErr != nil {
		resp.Diagnostics.AddError("Error activating backup policy",
			fmt.Sprintf("The policy %q was created as a draft but could not be set to %s: %s", created.Name, plan.State.ValueString(), activateErr))
	}
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.GetPolicy(ctx, state.ID.ValueString())
	if errors.Is(err, client.ErrResourceNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading backup policy", err.Error())
		return
	}
	setFromPolicy(&state, current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update sends one PATCH holding only the fields that changed.
func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	patch := changes(plan, state)
	var policy client.Policy
	var err error
	if patch.Empty() {
		policy, err = r.client.GetPolicy(ctx, id)
	} else {
		policy, err = r.client.UpdatePolicy(ctx, id, patch)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating backup policy", err.Error())
		return
	}
	setFromPolicy(&plan, policy)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func changes(plan, state Model) client.UpdatePolicyRequest {
	var patch client.UpdatePolicyRequest
	if !plan.Name.Equal(state.Name) {
		patch.Name = plan.Name.ValueStringPointer()
	}
	// Leaving an optional text out of the configuration clears it, which the service
	// takes as an empty string.
	if plan.DisplayName.ValueString() != state.DisplayName.ValueString() {
		patch.DisplayName = ptr(plan.DisplayName.ValueString())
	}
	if plan.OwnerSubject.ValueString() != state.OwnerSubject.ValueString() {
		patch.OwnerSubject = ptr(plan.OwnerSubject.ValueString())
	}
	if !plan.State.IsUnknown() && !plan.State.Equal(state.State) {
		patch.State = plan.State.ValueStringPointer()
	}
	if !plan.OnUnmatch.Equal(state.OnUnmatch) {
		patch.OnUnmatch = plan.OnUnmatch.ValueStringPointer()
	}
	if rule := ruleToClient(plan.Rule); !reflect.DeepEqual(rule, ruleToClient(state.Rule)) {
		patch.Rule = &rule
	}
	if target := targetToClient(plan.Target); target != targetToClient(state.Target) {
		patch.Target = &target
	}
	return patch
}

func ptr[T any](v T) *T { return &v }

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeletePolicy(ctx, state.ID.ValueString()); err != nil && !errors.Is(err, client.ErrResourceNotFound) {
		resp.Diagnostics.AddError("Error deleting backup policy", err.Error())
	}
}

// ImportState takes the policy id. It must be a UUID, so the id can never address another
// path once it is used in a request.
func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !uuidPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import id",
			fmt.Sprintf("The import id must be the UUID of the backup policy, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// ruleToClient and targetToClient accept a missing object, which only an imported policy has
// before its first read.
func ruleToClient(rule *RuleModel) client.PolicyRule {
	if rule == nil {
		return client.PolicyRule{}
	}
	result := client.PolicyRule{Operator: rule.Operator.ValueString(), Conditions: make([]client.PolicyCondition, len(rule.Conditions))}
	for i, condition := range rule.Conditions {
		values := make([]string, len(condition.Values))
		for j, value := range condition.Values {
			values[j] = value.ValueString()
		}
		result.Conditions[i] = client.PolicyCondition{
			Field: condition.Field.ValueString(), Op: condition.Op.ValueString(),
			Key: condition.Key.ValueString(), Values: values,
		}
	}
	return result
}

func targetToClient(target *TargetModel) client.PolicyTarget {
	if target == nil {
		return client.PolicyTarget{}
	}
	return client.PolicyTarget{Vault: target.Vault.ValueString(), TemplateRef: target.TemplateRef.ValueString()}
}

// nullIfEmpty maps the empty string the API omits to null, so an unset attribute plans clean.
func nullIfEmpty(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func setFromPolicy(model *Model, policy client.Policy) {
	model.ID = types.StringValue(policy.ID)
	model.URN = types.StringValue(policy.URN)
	model.TenantID = types.StringValue(policy.TenantID)
	model.SchemaVersion = types.StringValue(string(policy.SchemaVersion))
	model.Name = types.StringValue(policy.Name)
	model.DisplayName = nullIfEmpty(policy.DisplayName)
	model.OwnerSubject = nullIfEmpty(policy.OwnerSubject)
	model.State = types.StringValue(policy.State)
	model.OnUnmatch = types.StringValue(policy.OnUnmatch)
	model.CreatedAt = types.StringValue(policy.CreatedAt)
	model.UpdatedAt = types.StringValue(policy.UpdatedAt)
	model.Target = &TargetModel{Vault: types.StringValue(policy.Target.Vault), TemplateRef: types.StringValue(policy.Target.TemplateRef)}

	model.Rule = &RuleModel{Operator: types.StringValue(policy.Rule.Operator), Conditions: make([]ConditionModel, len(policy.Rule.Conditions))}
	for i, condition := range policy.Rule.Conditions {
		values := make([]types.String, len(condition.Values))
		for j, value := range condition.Values {
			values[j] = types.StringValue(value)
		}
		model.Rule.Conditions[i] = ConditionModel{
			Field: types.StringValue(condition.Field), Op: types.StringValue(condition.Op),
			Key: nullIfEmpty(condition.Key), Values: values,
		}
	}
}
