// Package backuppolicy implements the asc_backup_policy data source.
package backuppolicy

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/nl-ams-dspc/terraform-provider-asc/internal/client"
)

var (
	_ datasource.DataSource              = &DataSource{}
	_ datasource.DataSourceWithConfigure = &DataSource{}
)

type dataSourceClient interface {
	ListPolicies(context.Context) ([]client.Policy, error)
}

type DataSource struct {
	client dataSourceClient
}

// Model mirrors the asc_backup_policy resource; only name is an input.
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
	Rule          RuleModel    `tfsdk:"rule"`
	Target        TargetModel  `tfsdk:"target"`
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

func NewDataSource() datasource.DataSource { return &DataSource{} }

func (d *DataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_backup_policy"
}

func (d *DataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks up an ASC backup policy by name.",
		Attributes: map[string]schema.Attribute{
			"name":           schema.StringAttribute{Description: "Name of the policy to find.", Required: true},
			"id":             schema.StringAttribute{Description: "UUID of the policy.", Computed: true},
			"urn":            schema.StringAttribute{Description: "URN of the policy.", Computed: true},
			"tenant_id":      schema.StringAttribute{Description: "Identifier of the tenant that owns the policy.", Computed: true},
			"schema_version": schema.StringAttribute{Description: "Version of the policy schema.", Computed: true},
			"display_name":   schema.StringAttribute{Description: "Human readable name of the policy, null when it has none.", Computed: true},
			"owner_subject":  schema.StringAttribute{Description: "Subject that owns the policy, null when it has none.", Computed: true},
			"state":          schema.StringAttribute{Description: "Lifecycle state of the policy: draft, active or disabled.", Computed: true},
			"on_unmatch":     schema.StringAttribute{Description: "What happens to backups of resources that stop matching the rule: keep or delete.", Computed: true},
			"rule": schema.SingleNestedAttribute{
				Description: "Rule that selects the resources the policy applies to.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"operator": schema.StringAttribute{Description: "How the conditions combine: AND or OR.", Computed: true},
					"conditions": schema.ListNestedAttribute{
						Description: "Conditions of the rule, in the order the policy holds them.",
						Computed:    true,
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"field":  schema.StringAttribute{Description: "What the condition tests: type or tag.", Computed: true},
							"op":     schema.StringAttribute{Description: "eq or in.", Computed: true},
							"key":    schema.StringAttribute{Description: "Name of the tag a tag condition tests, null for a type condition.", Computed: true},
							"values": schema.ListAttribute{Description: "Values the condition matches.", Computed: true, ElementType: types.StringType},
						}},
					},
				},
			},
			"target": schema.SingleNestedAttribute{
				Description: "Where the backups of the policy go.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"vault":        schema.StringAttribute{Description: "Vault that receives the backups.", Computed: true},
					"template_ref": schema.StringAttribute{Description: "Backup template in use.", Computed: true},
				},
			},
			"created_at": schema.StringAttribute{Description: "Time the policy was created, RFC 3339.", Computed: true},
			"updated_at": schema.StringAttribute{Description: "Time the policy was last updated, RFC 3339.", Computed: true},
		},
	}
}

func (d *DataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	runtime, ok := req.ProviderData.(*client.Runtime)
	if !ok {
		resp.Diagnostics.AddError("Unexpected data source configuration", fmt.Sprintf("Expected *client.Runtime, got %T.", req.ProviderData))
		return
	}
	d.client = runtime
}

func (d *DataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var name types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("name"), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	policies, err := d.client.ListPolicies(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list backup policies", err.Error())
		return
	}
	var matches []client.Policy
	for _, policy := range policies {
		if policy.Name == name.ValueString() {
			matches = append(matches, policy)
		}
	}
	switch len(matches) {
	case 0:
		resp.Diagnostics.AddError("Backup policy not found", fmt.Sprintf("No backup policy is named %q.", name.ValueString()))
		return
	case 1:
	default:
		resp.Diagnostics.AddError("Backup policy name is ambiguous", fmt.Sprintf("%d backup policies are named %q.", len(matches), name.ValueString()))
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, toModel(matches[0]))...)
}

func nullIfEmpty(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func toModel(policy client.Policy) *Model {
	model := &Model{
		ID:            types.StringValue(policy.ID),
		URN:           types.StringValue(policy.URN),
		TenantID:      types.StringValue(policy.TenantID),
		SchemaVersion: types.StringValue(string(policy.SchemaVersion)),
		Name:          types.StringValue(policy.Name),
		DisplayName:   nullIfEmpty(policy.DisplayName),
		OwnerSubject:  nullIfEmpty(policy.OwnerSubject),
		State:         types.StringValue(policy.State),
		OnUnmatch:     types.StringValue(policy.OnUnmatch),
		CreatedAt:     types.StringValue(policy.CreatedAt),
		UpdatedAt:     types.StringValue(policy.UpdatedAt),
		Target:        TargetModel{Vault: types.StringValue(policy.Target.Vault), TemplateRef: types.StringValue(policy.Target.TemplateRef)},
		Rule:          RuleModel{Operator: types.StringValue(policy.Rule.Operator), Conditions: make([]ConditionModel, len(policy.Rule.Conditions))},
	}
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
	return model
}
