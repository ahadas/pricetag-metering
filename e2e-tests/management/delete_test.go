package management

import (
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

// missingID is a well-formed UUID that no resource in the stack carries.
const missingID = "00000000-0000-0000-0000-000000000000"

// Deletes must be honest about absence: a 204 for an id that never existed
// hides a typo in a client, and hides a handler wired to the wrong store.
func TestDeleteMissing_Returns404(t *testing.T) {
	for _, path := range []string{"/api/v1/rates/", "/api/v1/budgets/", "/api/v1/budget_policies/"} {
		resp := harness.DoRequest(t, "DELETE", path+missingID, nil)
		harness.RequireStatus(t, resp, http.StatusNotFound)
	}
}

// A budget policy can be deleted like any other object, and the delete is
// observable: the row is gone on the next read. PR #184 changed exactly this
// path, and no e2e test covered it.
func TestBudgetPolicyDelete_RemovesAndThen404s(t *testing.T) {
	rateID := harness.CreateRate(t, "delete-policy-rate", "delete-policy", 1)
	budgetID := harness.CreateBudget(t, "delete-policy-budget", 1000)

	resp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, resp), &created)
	policyID := created["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "DELETE", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNoContent)

	resp = harness.DoRequest(t, "GET", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)

	// Deleting it again is a delete of something that no longer exists.
	resp = harness.DoRequest(t, "DELETE", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)
}

// A budget still referenced by a policy cannot be deleted; the API reports
// the conflict rather than orphaning the policy.
func TestBudgetDelete_InUseReturns409(t *testing.T) {
	rateID := harness.CreateRate(t, "budget-in-use-rate", "budget-in-use", 1)
	budgetID := harness.CreateBudget(t, "budget-in-use-budget", 1000)

	resp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)

	resp = harness.DoRequest(t, "DELETE", "/api/v1/budgets/"+budgetID, nil)
	harness.RequireStatus(t, resp, http.StatusConflict)
}
