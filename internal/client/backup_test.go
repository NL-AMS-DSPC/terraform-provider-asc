package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The policy calls reach the backup prefix, send only what changed in a PATCH, and map 404
// and 409 to the sentinel errors resources rely on.
func TestBackupPolicyRequests(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	rename := "renamed"
	empty := ""

	cases := []struct {
		name       string
		call       func(*Runtime) error
		status     int
		wantMethod string
		wantPath   string
		wantBody   string
		wantErr    error
	}{
		{
			name: "create sends the full policy and no state",
			call: func(c *Runtime) error {
				_, err := c.CreatePolicy(context.Background(), CreatePolicyRequest{
					Name: "gold", Rule: PolicyRule{Operator: "AND", Conditions: []PolicyCondition{{Field: "type", Op: "in", Values: []string{"vm"}}}},
					Target: PolicyTarget{Vault: "vault-ceph", TemplateRef: "DefaultPolicyTemplate"}, OnUnmatch: "keep",
				})
				return err
			},
			status: http.StatusCreated, wantMethod: http.MethodPost, wantPath: "/api/backup/v1/policies",
			wantBody: `{"name":"gold","rule":{"operator":"AND","conditions":[{"field":"type","op":"in","values":["vm"]}]},` +
				`"target":{"vault":"vault-ceph","templateRef":"DefaultPolicyTemplate"},"onUnmatch":"keep"}`,
		},
		{
			name: "update sends only the changed fields",
			call: func(c *Runtime) error {
				_, err := c.UpdatePolicy(context.Background(), id, UpdatePolicyRequest{Name: &rename, DisplayName: &empty})
				return err
			},
			status: http.StatusOK, wantMethod: http.MethodPatch, wantPath: "/api/backup/v1/policies/" + id,
			wantBody: `{"name":"renamed","displayName":""}`,
		},
		{
			name:   "a missing policy is not found",
			call:   func(c *Runtime) error { _, err := c.GetPolicy(context.Background(), id); return err },
			status: http.StatusNotFound, wantMethod: http.MethodGet, wantPath: "/api/backup/v1/policies/" + id, wantErr: ErrResourceNotFound,
		},
		{
			name: "a taken name is a conflict",
			call: func(c *Runtime) error {
				_, err := c.CreatePolicy(context.Background(), CreatePolicyRequest{Name: "gold"})
				return err
			},
			status: http.StatusConflict, wantMethod: http.MethodPost, wantPath: "/api/backup/v1/policies",
			wantBody: `{"name":"gold","rule":{"operator":"","conditions":null},"target":{"vault":""}}`, wantErr: ErrResourceConflict,
		},
		{
			name:   "delete of an absent policy is not found",
			call:   func(c *Runtime) error { return c.DeletePolicy(context.Background(), id) },
			status: http.StatusNotFound, wantMethod: http.MethodDelete, wantPath: "/api/backup/v1/policies/" + id, wantErr: ErrResourceNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var method, path, body string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/realms/realm/protocol/openid-connect/token" {
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "token", "expires_in": 300})
					return
				}
				raw, _ := io.ReadAll(r.Body)
				method, path, body = r.Method, r.URL.Path, string(raw)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{}`))
			}))
			t.Cleanup(server.Close)
			config, err := NewConfig(server.URL, "tenant", server.URL, "realm", "client", "secret", 0)
			if err != nil {
				t.Fatal(err)
			}

			err = tc.call(NewRuntime(config))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if method != tc.wantMethod || path != tc.wantPath {
				t.Errorf("request = %s %s, want %s %s", method, path, tc.wantMethod, tc.wantPath)
			}
			if tc.wantBody != "" && body != tc.wantBody {
				t.Errorf("body = %s, want %s", body, tc.wantBody)
			}
		})
	}
}
