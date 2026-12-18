package balance

import (
	"context"
	"fmt"
	"time"

	"github.com/opendatahub-io/ai-metering-service/internal/api"
	"github.com/opendatahub-io/ai-metering-service/internal/period"
	"github.com/opendatahub-io/ai-metering-service/internal/store"
)

// The utilization projection: a budget's current-period spend against its
// opening balance, computable at any time from the ledger — the mirror of
// what the renewal process enforces.

// Utilization computes one budget's current-period utilization snapshot
// from the ledger — the shared body of every utilization endpoint: the
// per-budget API, the admin collection, and the self-scoped view. Pure
// ledger derivation, no Redis access; the same windows rebuildBalance
// sums, so every surface reports the state admission enforces.
func Utilization(ctx context.Context, s store.Store, tenantID string, budget api.BudgetResource, now time.Time) (api.BudgetUtilization, error) {
	d, err := period.Parse(budget.Spec.PeriodDuration)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("parse period duration %q: %w", budget.Spec.PeriodDuration, err)
	}
	window, err := period.WindowAt(budget.Spec.PeriodStart, d, now)
	if err != nil {
		return api.BudgetUtilization{}, err
	}
	policies, err := s.FindPoliciesForBudget(ctx, tenantID, budget.Metadata.ID)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("find policies: %w", err)
	}

	// The same windows rebuildBalance sums: the completed previous period
	// (skipped in the first period — nothing has completed to earn carry
	// or accrue debt) and the current period up to now.
	prevSpent := int64(0)
	if !window.PrevStart.Equal(window.CurrentStart) {
		prevSpent, err = s.SumBudgetCharges(ctx, tenantID, budget.Metadata.ID, window.PrevStart, window.CurrentStart)
		if err != nil {
			return api.BudgetUtilization{}, fmt.Errorf("sum previous period charges: %w", err)
		}
	}
	spent, err := s.SumBudgetCharges(ctx, tenantID, budget.Metadata.ID, window.CurrentStart, now)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("sum current period charges: %w", err)
	}
	u := ComputeUtilization(budget, policies, window, prevSpent, spent, now)
	u.Allocation = effectiveAllocation(policies)
	return u, nil
}

// UserUtilization is the per-user variant of Utilization: it sums only
// the given user's charges, so the resulting spent/remaining/burn reflect
// the user's individual allocation counter, not the shared pool.
func UserUtilization(ctx context.Context, s store.Store, tenantID, user string, budget api.BudgetResource, now time.Time) (api.BudgetUtilization, error) {
	d, err := period.Parse(budget.Spec.PeriodDuration)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("parse period duration %q: %w", budget.Spec.PeriodDuration, err)
	}
	window, err := period.WindowAt(budget.Spec.PeriodStart, d, now)
	if err != nil {
		return api.BudgetUtilization{}, err
	}
	policies, err := s.FindPoliciesForBudget(ctx, tenantID, budget.Metadata.ID)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("find policies: %w", err)
	}

	prevSpent := int64(0)
	if !window.PrevStart.Equal(window.CurrentStart) {
		prevSpent, err = s.SumBudgetChargesForUser(ctx, tenantID, budget.Metadata.ID, user, window.PrevStart, window.CurrentStart)
		if err != nil {
			return api.BudgetUtilization{}, fmt.Errorf("sum previous period user charges: %w", err)
		}
	}
	spent, err := s.SumBudgetChargesForUser(ctx, tenantID, budget.Metadata.ID, user, window.CurrentStart, now)
	if err != nil {
		return api.BudgetUtilization{}, fmt.Errorf("sum current period user charges: %w", err)
	}
	u := ComputeUtilization(budget, policies, window, prevSpent, spent, now)
	u.Allocation = effectiveAllocation(policies)
	return u, nil
}

// ComputeUtilization derives a budget's current-period utilization
// snapshot from the ledger sums. Pure: no Redis access — opening minus
// spent is the same balance rebuildBalance writes, so the API reports the
// state admission enforces. spent is the current period's charges summed
// to now; prevSpent the completed period's (zero in the first period —
// the caller skips the sum, matching rebuildBalance).
func ComputeUtilization(budget api.BudgetResource, policies []api.BudgetPolicyResource, window period.Window, prevSpent, spent int64, now time.Time) api.BudgetUtilization {
	u := api.BudgetUtilization{
		BudgetID:   budget.Metadata.ID,
		BudgetName: budget.Spec.Name,
		Limit:      budget.Spec.Limit,
		Period:     api.UtilizationPeriod{Start: window.CurrentStart, End: window.NextEnd},
		Spent:      spent,
		PrevSpent:  prevSpent,
	}

	if window.PrevStart.Equal(window.CurrentStart) {
		// First period: nothing completed to earn carry or accrue debt —
		// the limit stands as the opening.
		u.Opening = budget.Spec.Limit
	} else {
		u.PrevOverage = max(0, prevSpent-budget.Spec.Limit)
		u.Carry, u.CarriedDebt = openingParts(budget.Spec, policies, prevSpent)
		u.Opening = budget.Spec.Limit + u.Carry - u.CarriedDebt
	}

	u.Remaining = u.Opening - spent
	u.Overage = max(0, -u.Remaining)
	if u.Opening > 0 {
		ratio := float64(spent) / float64(u.Opening)
		u.Utilization = &ratio
	}

	if elapsed := now.Sub(window.CurrentStart); elapsed >= 24*time.Hour {
		rate := float64(spent) / (elapsed.Hours() / 24)
		u.BurnRate = &rate
		if u.Remaining > 0 && rate > 0 {
			days := float64(u.Remaining) / rate
			exhaustion := now.Add(time.Duration(days * float64(24*time.Hour)))
			u.ProjectedExhaustion = &exhaustion
		}
	}
	return u
}

// effectiveAllocation returns "user" if any policy for the budget uses
// per-user allocation, empty string otherwise (shared is the default and
// omitted from JSON).
func effectiveAllocation(policies []api.BudgetPolicyResource) string {
	for _, p := range policies {
		if p.Spec.EffectiveAllocation() == api.AllocationUser {
			return api.AllocationUser
		}
	}
	return ""
}
