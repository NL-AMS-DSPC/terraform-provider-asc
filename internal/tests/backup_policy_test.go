package tests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/nl-ams-dspc/terraform-provider-asc/internal/client"
)

const (
	policiesPath   = "/api/backup/v1/policies"
	maxFakePolicys = 8
)

func policyID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// policyStore enforces the backup service rules the provider depends on: every new policy
// is a draft, names are unique among live policies, a state change must be an allowed one,
// PATCH applies only the fields it carries, and a deleted policy is gone.
type policyStore struct {
	mu       sync.Mutex
	policies map[string]*client.Policy
	next     int
	posts    int
	patches  []map[string]json.RawMessage
}

func newPolicyStore() *policyStore { return &policyStore{policies: map[string]*client.Policy{}} }

func writeError(w http.ResponseWriter, status int, message string) {
	writeBare(w, status, map[string]any{"error": http.StatusText(status), "message": message, "code": status})
}

func (s *policyStore) nameTaken(name, except string) bool {
	for id, policy := range s.policies {
		if id != except && policy.Name == name {
			return true
		}
	}
	return false
}

// wirePolicy omits empty strings like the service does.
func wirePolicy(p client.Policy) map[string]any {
	out := map[string]any{
		"id": p.ID, "urn": p.URN, "schemaVersion": 1, "tenantId": "tenant-1", "name": p.Name, "state": p.State,
		"rule": p.Rule, "target": p.Target, "onUnmatch": p.OnUnmatch, "createdAt": p.CreatedAt, "updatedAt": p.UpdatedAt,
	}
	if p.DisplayName != "" {
		out["displayName"] = p.DisplayName
	}
	if p.OwnerSubject != "" {
		out["ownerSubject"] = p.OwnerSubject
	}
	return out
}

func stateChangeAllowed(from, to string) bool {
	return from == to || (from == "draft" && to == "active") || (from == "active" && to == "disabled") || (from == "disabled" && to == "active")
}

func (s *policyStore) handlers() map[string]http.HandlerFunc {
	handlers := map[string]http.HandlerFunc{
		"GET " + policiesPath: func(w http.ResponseWriter, _ *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			list := []map[string]any{}
			for i := 1; i <= maxFakePolicys; i++ {
				if p, ok := s.policies[policyID(i)]; ok {
					list = append(list, wirePolicy(*p))
				}
			}
			writeBare(w, http.StatusOK, list)
		},
		"POST " + policiesPath: func(w http.ResponseWriter, r *http.Request) {
			var body client.CreatePolicyRequest
			raw := map[string]json.RawMessage{}
			_ = json.NewDecoder(r.Body).Decode(&raw)
			if _, ok := raw["state"]; ok {
				writeError(w, http.StatusBadRequest, "state is not accepted on create")
				return
			}
			rawBody, _ := json.Marshal(raw)
			_ = json.Unmarshal(rawBody, &body)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.posts++
			if s.nameTaken(body.Name, "") {
				writeError(w, http.StatusConflict, "policy name already exists")
				return
			}
			if body.OnUnmatch == "" {
				body.OnUnmatch = "keep"
			}
			if body.Target.TemplateRef == "" {
				body.Target.TemplateRef = "DefaultPolicyTemplate"
			}
			s.next++
			now := time.Date(2026, 1, 1, 0, 0, s.next, 0, time.UTC).Format(time.RFC3339)
			policy := &client.Policy{
				ID: policyID(s.next), URN: "urn:policy:" + policyID(s.next), Name: body.Name, DisplayName: body.DisplayName,
				OwnerSubject: body.OwnerSubject, State: "draft", Rule: body.Rule, Target: body.Target, OnUnmatch: body.OnUnmatch,
				CreatedAt: now, UpdatedAt: now,
			}
			s.policies[policy.ID] = policy
			writeBare(w, http.StatusCreated, wirePolicy(*policy))
		},
	}
	for i := 1; i <= maxFakePolicys; i++ {
		id := policyID(i)
		handlers["GET "+policiesPath+"/"+id] = func(w http.ResponseWriter, _ *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			policy, ok := s.policies[id]
			if !ok {
				writeError(w, http.StatusNotFound, "policy not found")
				return
			}
			writeBare(w, http.StatusOK, wirePolicy(*policy))
		}
		handlers["PATCH "+policiesPath+"/"+id] = func(w http.ResponseWriter, r *http.Request) {
			raw := map[string]json.RawMessage{}
			_ = json.NewDecoder(r.Body).Decode(&raw)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.patches = append(s.patches, raw)
			policy, ok := s.policies[id]
			if !ok {
				writeError(w, http.StatusNotFound, "policy not found")
				return
			}
			var body struct {
				Name         *string              `json:"name"`
				DisplayName  *string              `json:"displayName"`
				OwnerSubject *string              `json:"ownerSubject"`
				State        *string              `json:"state"`
				Rule         *client.PolicyRule   `json:"rule"`
				Target       *client.PolicyTarget `json:"target"`
				OnUnmatch    *string              `json:"onUnmatch"`
			}
			rawBody, _ := json.Marshal(raw)
			_ = json.Unmarshal(rawBody, &body)
			if body.State != nil && !stateChangeAllowed(policy.State, *body.State) {
				writeError(w, http.StatusConflict, "state change not allowed")
				return
			}
			if body.Name != nil && s.nameTaken(*body.Name, id) {
				writeError(w, http.StatusConflict, "policy name already exists")
				return
			}
			if body.Name != nil {
				policy.Name = *body.Name
			}
			if body.DisplayName != nil {
				policy.DisplayName = *body.DisplayName
			}
			if body.OwnerSubject != nil {
				policy.OwnerSubject = *body.OwnerSubject
			}
			if body.State != nil {
				policy.State = *body.State
			}
			if body.Rule != nil {
				policy.Rule = *body.Rule
			}
			if body.Target != nil {
				policy.Target = *body.Target
			}
			if body.OnUnmatch != nil {
				policy.OnUnmatch = *body.OnUnmatch
			}
			policy.UpdatedAt = time.Date(2026, 2, 1, 0, 0, len(s.patches), 0, time.UTC).Format(time.RFC3339)
			writeBare(w, http.StatusOK, wirePolicy(*policy))
		}
		handlers["DELETE "+policiesPath+"/"+id] = func(w http.ResponseWriter, _ *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if _, ok := s.policies[id]; !ok {
				writeError(w, http.StatusNotFound, "policy not found")
				return
			}
			delete(s.policies, id)
			w.WriteHeader(http.StatusNoContent)
		}
	}
	return handlers
}

func (s *policyStore) counts() (posts int, patches int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts, len(s.patches)
}

func policyConfig(fields string) string {
	return `
resource "asc_backup_policy" "test" {
` + fields + `
}`
}

const goldRule = `
  rule = {
    conditions = [
      { field = "type", op = "in", values = ["vm"] },
      { field = "tag", op = "eq", key = "AtosBackup", values = ["Gold"] },
    ]
  }`

func TestBackupPolicyCreateActivateImportAndDestroy(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	config := environment.providerConfig() + policyConfig(`
  name          = "gold"
  display_name  = "Gold backups"
  owner_subject = "team-a"
  state         = "active"
  target        = { vault = "vault-ceph" }`+goldRule)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("asc_backup_policy.test", "id", policyID(1)),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "active"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "on_unmatch", "keep"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "rule.operator", "AND"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "rule.conditions.1.key", "AtosBackup"),
				resource.TestCheckNoResourceAttr("asc_backup_policy.test", "rule.conditions.0.key"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "target.template_ref", "DefaultPolicyTemplate"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "schema_version", "1"),
			),
		},
		{ResourceName: "asc_backup_policy.test", ImportState: true, ImportStateId: policyID(1), ImportStateVerify: true},
		{ResourceName: "asc_backup_policy.test", ImportState: true, ImportStateId: "../x", ExpectError: regexp.MustCompile(`must be the UUID`)},
	}})

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.policies) != 0 {
		t.Errorf("policies left after destroy = %d, want none", len(store.policies))
	}
	if store.posts != 1 || len(store.patches) != 1 {
		t.Errorf("POST = %d, PATCH = %d, want one POST then one PATCH that activates", store.posts, len(store.patches))
	}
}

func TestBackupPolicyUpdatesInPlaceWithOnePatch(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	before := environment.providerConfig() + policyConfig(`
  name       = "gold"
  target     = { vault = "vault-ceph" }`+goldRule)
	after := environment.providerConfig() + policyConfig(`
  name       = "gold-v2"
  on_unmatch = "delete"
  target     = { vault = "vault-ceph" }
  rule = {
    operator   = "OR"
    conditions = [{ field = "type", op = "in", values = ["vm", "db"] }]
  }`)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{Config: before},
		{
			Config:           after,
			ConfigPlanChecks: inPlace("asc_backup_policy.test"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("asc_backup_policy.test", "id", policyID(1)),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "name", "gold-v2"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "on_unmatch", "delete"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "rule.operator", "OR"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "rule.conditions.#", "1"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "rule.conditions.0.values.1", "db"),
				func(*terraform.State) error {
					store.mu.Lock()
					defer store.mu.Unlock()
					if store.posts != 1 || len(store.patches) != 1 {
						return fmt.Errorf("POST = %d, PATCH = %d, want 1 and 1", store.posts, len(store.patches))
					}
					for _, key := range []string{"name", "onUnmatch", "rule"} {
						if _, ok := store.patches[0][key]; !ok {
							return fmt.Errorf("PATCH lacks %s: %v", key, store.patches[0])
						}
					}
					for _, key := range []string{"state", "target", "displayName", "ownerSubject"} {
						if _, ok := store.patches[0][key]; ok {
							return fmt.Errorf("PATCH holds unchanged field %s", key)
						}
					}
					return nil
				},
			),
		},
	}})
}

func TestBackupPolicyStateChanges(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	withState := func(state string) string {
		return environment.providerConfig() + policyConfig(`
  name   = "gold"
  state  = "`+state+`"
  target = { vault = "vault-ceph" }`+goldRule)
	}

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{
			// A rule the service would refuse fails at plan time too.
			ExpectError: regexp.MustCompile(`exactly one value`),
			Config: environment.providerConfig() + policyConfig(`
  name   = "gold"
  state  = "active"
  target = { vault = "vault-ceph" }
  rule   = { conditions = [{ field = "type", op = "eq", values = ["vm", "db"] }] }`),
		},
		{Config: withState("active"), Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "active")},
		{
			Config: withState("disabled"), ConfigPlanChecks: inPlace("asc_backup_policy.test"),
			Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "disabled"),
		},
		{
			Config: withState("active"), ConfigPlanChecks: inPlace("asc_backup_policy.test"),
			Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "active"),
		},
		{Config: withState("draft"), ExpectError: regexp.MustCompile(`(?s)cannot move from active to draft.*Allowed changes`)},
	}})
	if _, patches := store.counts(); patches != 3 {
		t.Errorf("PATCH count = %d, want 3: activate, disable, activate and nothing for the refused changes", patches)
	}
}

func TestBackupPolicyWithoutStateStaysDraftAndOptionalTextsPlanClean(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	full := environment.providerConfig() + policyConfig(`
  name          = "gold"
  display_name  = "Gold backups"
  owner_subject = "team-a"
  target        = { vault = "vault-ceph", template_ref = "DefaultPolicyTemplate" }`+goldRule)
	bare := environment.providerConfig() + policyConfig(`
  name   = "gold"
  target = { vault = "vault-ceph", template_ref = "DefaultPolicyTemplate" }`+goldRule)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{Config: full, Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "draft")},
		{Config: full, PlanOnly: true},
		{
			Config: bare, ConfigPlanChecks: inPlace("asc_backup_policy.test"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("asc_backup_policy.test", "display_name"),
				resource.TestCheckNoResourceAttr("asc_backup_policy.test", "owner_subject"),
				resource.TestCheckResourceAttr("asc_backup_policy.test", "state", "draft"),
			),
		},
		{Config: bare, PlanOnly: true},
		{
			Config: bare, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	}})
	if _, patches := store.counts(); patches != 1 {
		t.Errorf("PATCH count = %d, want 1 (clearing display_name and owner_subject together)", patches)
	}
}

func TestBackupPolicyDeletedOutsideTerraformIsRecreated(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	config := environment.providerConfig() + policyConfig(`
  name   = "gold"
  target = { vault = "vault-ceph" }`+goldRule)

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{Config: config, Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "id", policyID(1))},
		{
			Config: config,
			PreConfig: func() {
				store.mu.Lock()
				defer store.mu.Unlock()
				store.policies = map[string]*client.Policy{}
			},
			Check: resource.TestCheckResourceAttr("asc_backup_policy.test", "id", policyID(2)),
		},
	}})
}

func TestBackupPolicyDataSourceFindsByName(t *testing.T) {
	store := newPolicyStore()
	environment := newTestEnvironment(t, store.handlers())
	resourceConfig := environment.providerConfig() + policyConfig(`
  name          = "gold"
  display_name  = "Gold backups"
  state         = "active"
  target        = { vault = "vault-ceph" }`+goldRule)
	lookup := func(name string) string {
		return resourceConfig + fmt.Sprintf(`
data "asc_backup_policy" "test" {
  name       = %q
  depends_on = [asc_backup_policy.test]
}`, name)
	}

	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: providerFactories, Steps: []resource.TestStep{
		{
			Config: lookup("gold"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrPair("data.asc_backup_policy.test", "id", "asc_backup_policy.test", "id"),
				resource.TestCheckResourceAttr("data.asc_backup_policy.test", "state", "active"),
				resource.TestCheckResourceAttr("data.asc_backup_policy.test", "display_name", "Gold backups"),
				resource.TestCheckResourceAttr("data.asc_backup_policy.test", "target.vault", "vault-ceph"),
				resource.TestCheckResourceAttr("data.asc_backup_policy.test", "rule.conditions.1.key", "AtosBackup"),
				resource.TestCheckNoResourceAttr("data.asc_backup_policy.test", "owner_subject"),
			),
		},
		{Config: lookup("silver"), ExpectError: regexp.MustCompile(`No backup policy is named "silver"`)},
	}})
}
