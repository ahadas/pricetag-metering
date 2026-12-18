package negative

import (
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

const otherTenant = "other-tenant"

// Tenant scoping is the security boundary, and one resource proves nothing
// about the others: each handler resolves the tenant itself. The owning
// tenant must still see the object, so a read broken for everyone fails here
// too.
func TestTenantIsolation_AcrossResources(t *testing.T) {
	rateResp := harness.DoRequest(t, "POST", "/api/v1/rates", map[string]any{
		"name":  "isolation-rate",
		"items": []map[string]any{{"resource": map[string]string{"model": "isolation"}, "costs": map[string]int64{"input_tokens": 1}}},
	})
	harness.RequireStatus(t, rateResp, http.StatusCreated)
	var rate map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, rateResp), &rate)
	rateID := rate["metadata"].(map[string]any)["id"].(string)

	budgetResp := harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            "isolation-budget",
		"limit":           1000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	harness.RequireStatus(t, budgetResp, http.StatusCreated)
	var budget map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, budgetResp), &budget)
	budgetID := budget["metadata"].(map[string]any)["id"].(string)

	policyResp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, policyResp, http.StatusCreated)
	var policy map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, policyResp), &policy)
	policyID := policy["metadata"].(map[string]any)["id"].(string)

	for _, path := range []string{
		"/api/v1/rates/" + rateID,
		"/api/v1/budgets/" + budgetID,
		"/api/v1/budget_policies/" + policyID,
	} {
		harness.RequireStatus(t, harness.DoRequestTenant(t, "GET", path, nil, harness.Tenant), http.StatusOK)
		harness.RequireStatus(t, harness.DoRequestTenant(t, "GET", path, nil, otherTenant), http.StatusNotFound)
	}
}

// The tenant comes from the header on every management route, so the header
// is required on every management route — a handler registered outside the
// guarded group is exactly the bug this catches.
func TestMissingTenantHeader_AllManagementRoutes(t *testing.T) {
	paths := []string{
		"/api/v1/rates",
		"/api/v1/budgets",
		"/api/v1/budget_policies",
		"/api/v1/usage",
		"/api/v1/utilization",
		"/api/v1/my/usage",
		"/api/v1/my/utilization",
		"/api/v1/catalog-rates",
	}
	for _, path := range paths {
		harness.RequireStatus(t, harness.DoRequestNoTenant(t, "GET", path, nil), http.StatusForbidden)
	}
}
