package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

const policiesPath = "/v1/policies"

// SchemaVersion is the policy schema version. The contract does not say whether the
// service sends it as a string or a number, so both are read as text.
type SchemaVersion string

func (v *SchemaVersion) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("null")) {
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*v = SchemaVersion(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("schemaVersion must be a string or a number: %w", err)
	}
	*v = SchemaVersion(number.String())
	return nil
}

// PolicyCondition is one test of a backup policy rule. Key names the tag for a tag
// condition and is left out for a type condition.
type PolicyCondition struct {
	Field  string   `json:"field"`
	Op     string   `json:"op"`
	Key    string   `json:"key,omitempty"`
	Values []string `json:"values"`
}

// PolicyRule selects the resources a policy applies to.
type PolicyRule struct {
	Operator   string            `json:"operator"`
	Conditions []PolicyCondition `json:"conditions"`
}

// PolicyTarget says where the backups of a policy go.
type PolicyTarget struct {
	Vault       string `json:"vault"`
	TemplateRef string `json:"templateRef,omitempty"`
}

// Policy is a backup policy as the backup service returns it.
type Policy struct {
	ID            string        `json:"id"`
	URN           string        `json:"urn"`
	SchemaVersion SchemaVersion `json:"schemaVersion"`
	TenantID      string        `json:"tenantId"`
	Name          string        `json:"name"`
	DisplayName   string        `json:"displayName"`
	OwnerSubject  string        `json:"ownerSubject"`
	State         string        `json:"state"`
	Rule          PolicyRule    `json:"rule"`
	Target        PolicyTarget  `json:"target"`
	OnUnmatch     string        `json:"onUnmatch"`
	CreatedAt     string        `json:"createdAt"`
	UpdatedAt     string        `json:"updatedAt"`
}

// CreatePolicyRequest is the body of a policy create. The service does not accept a state:
// a new policy is always a draft.
type CreatePolicyRequest struct {
	Name         string       `json:"name"`
	DisplayName  string       `json:"displayName,omitempty"`
	OwnerSubject string       `json:"ownerSubject,omitempty"`
	Rule         PolicyRule   `json:"rule"`
	Target       PolicyTarget `json:"target"`
	OnUnmatch    string       `json:"onUnmatch,omitempty"`
}

// UpdatePolicyRequest is a partial update: the service applies only the non-nil fields. A
// pointer to an empty string clears displayName or ownerSubject.
type UpdatePolicyRequest struct {
	Name         *string       `json:"name,omitempty"`
	DisplayName  *string       `json:"displayName,omitempty"`
	OwnerSubject *string       `json:"ownerSubject,omitempty"`
	State        *string       `json:"state,omitempty"`
	Rule         *PolicyRule   `json:"rule,omitempty"`
	Target       *PolicyTarget `json:"target,omitempty"`
	OnUnmatch    *string       `json:"onUnmatch,omitempty"`
}

// Empty reports whether the request would change nothing.
func (r UpdatePolicyRequest) Empty() bool {
	return r == UpdatePolicyRequest{}
}

func policyPath(id string) (string, error) {
	if err := checkSegments(id); err != nil {
		return "", err
	}
	return policiesPath + "/" + url.PathEscape(id), nil
}

// CreatePolicy creates a backup policy, which starts as a draft.
func (c *Runtime) CreatePolicy(ctx context.Context, input CreatePolicyRequest) (Policy, error) {
	var policy Policy
	if err := c.request(ctx, svcBackup, http.MethodPost, policiesPath, input, &policy); err != nil {
		return Policy{}, fmt.Errorf("create backup policy %q: %w", input.Name, err)
	}
	return policy, nil
}

// ListPolicies lists every live backup policy of the tenant.
func (c *Runtime) ListPolicies(ctx context.Context) ([]Policy, error) {
	var policies []Policy
	if err := c.get(ctx, svcBackup, policiesPath, &policies); err != nil {
		return nil, fmt.Errorf("list backup policies: %w", err)
	}
	return policies, nil
}

// GetPolicy reads one backup policy by its UUID.
func (c *Runtime) GetPolicy(ctx context.Context, id string) (Policy, error) {
	path, err := policyPath(id)
	if err != nil {
		return Policy{}, fmt.Errorf("read backup policy: %w", err)
	}
	var policy Policy
	if err := c.get(ctx, svcBackup, path, &policy); err != nil {
		return Policy{}, fmt.Errorf("read backup policy %q: %w", id, err)
	}
	return policy, nil
}

// UpdatePolicy applies the non-nil fields of input in one PATCH.
func (c *Runtime) UpdatePolicy(ctx context.Context, id string, input UpdatePolicyRequest) (Policy, error) {
	path, err := policyPath(id)
	if err != nil {
		return Policy{}, fmt.Errorf("update backup policy: %w", err)
	}
	var policy Policy
	if err := c.request(ctx, svcBackup, http.MethodPatch, path, input, &policy); err != nil {
		return Policy{}, fmt.Errorf("update backup policy %q: %w", id, err)
	}
	return policy, nil
}

// DeletePolicy deletes a backup policy; the service answers 404 when it is already gone.
func (c *Runtime) DeletePolicy(ctx context.Context, id string) error {
	path, err := policyPath(id)
	if err != nil {
		return fmt.Errorf("delete backup policy: %w", err)
	}
	if err := c.request(ctx, svcBackup, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("delete backup policy %q: %w", id, err)
	}
	return nil
}
