package harness

import (
	"net/http"
	"testing"
)

// CreateRate creates a rate whose single item matches model at inputCost BU
// per input token, and returns its id. One definition so a scenario that
// needs only a rate does not rebuild the fixture inline.
func CreateRate(t *testing.T, name, model string, inputCost int64) string {
	t.Helper()
	resp := DoRequest(t, "POST", "/api/v1/rates", map[string]any{
		"name": name,
		"items": []map[string]any{
			{"resource": map[string]string{"model": model}, "costs": map[string]int64{"input_tokens": inputCost}},
		},
	})
	RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	JSONUnmarshal(t, ReadBody(t, resp), &created)
	return created["metadata"].(map[string]any)["id"].(string)
}

// CreateBudget creates a drain budget anchored at the start of the current
// e2e period and returns its id.
func CreateBudget(t *testing.T, name string, limit int64) string {
	t.Helper()
	resp := DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            name,
		"limit":           limit,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	JSONUnmarshal(t, ReadBody(t, resp), &created)
	return created["metadata"].(map[string]any)["id"].(string)
}

// CreatePolicy binds a budget to subjects through a rate and returns its id.
func CreatePolicy(t *testing.T, budgetRef, rateRef string, subjects []map[string]string) string {
	t.Helper()
	resp := DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetRef,
		"rate_ref":   rateRef,
		"subjects":   subjects,
	})
	RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	JSONUnmarshal(t, ReadBody(t, resp), &created)
	return created["metadata"].(map[string]any)["id"].(string)
}
