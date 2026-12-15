package store

import (
	"context"
	"fmt"
	"time"

	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

type StoreErrorCode string

type StoreError interface {
	error
	Code() StoreErrorCode
	Message() string
}

type storeErr struct {
	code    StoreErrorCode
	message string
}

func (e *storeErr) Error() string {
	if e.message == "" {
		return string(e.code)
	}
	return fmt.Sprintf("%s: %s", e.code, e.message)
}

func (e *storeErr) Is(target error) bool {
	t, ok := target.(*storeErr)
	return ok && e.code == t.code
}

func (e *storeErr) Code() StoreErrorCode {
	return e.code
}

func (e *storeErr) Message() string {
	return e.message
}

var (
	ErrNotFound StoreError = &storeErr{code: "not_found"}
	ErrInUse    StoreError = &storeErr{code: "in_use"}
	ErrInternal StoreError = &storeErr{code: "internal"}
)

func NewErrNotFound(message string) StoreError {
	return &storeErr{code: "not_found", message: message}
}

func NewErrInUse(message string) StoreError {
	return &storeErr{code: "in_use", message: message}
}

func NewErrInternal(message string) StoreError {
	return &storeErr{code: "internal", message: message}
}

type Store interface {
	ListRates(ctx context.Context, tenantID string, pg Pagination) (*api.Listing[api.RateResource], StoreError)
	GetRate(ctx context.Context, tenantID, id string) (*api.RateResource, StoreError)
	CreateRate(ctx context.Context, tenantID string, rate *api.Rate, actor string) (*api.RateResource, StoreError)
	UpdateRate(ctx context.Context, tenantID, id string, rate *api.Rate, actor string) (*api.RateResource, StoreError)
	DeleteRate(ctx context.Context, tenantID, id string) StoreError

	ApplyCatalogRate(ctx context.Context, rate *api.CatalogRate) (*api.ResourceCatalogRate, StoreError)
	ListCatalogRates(ctx context.Context, pg Pagination, provider, modelPrefix string) (*api.Listing[api.ResourceCatalogRate], StoreError)
	GetCatalogRate(ctx context.Context, id string) (*api.ResourceCatalogRate, StoreError)

	ListBudgets(ctx context.Context, tenantID string, pg Pagination) (*api.Listing[api.BudgetResource], StoreError)
	GetBudget(ctx context.Context, tenantID, id string) (*api.BudgetResource, StoreError)
	ListAllBudgets(ctx context.Context, pg Pagination) (*api.Listing[api.BudgetResource], StoreError)
	CreateBudget(ctx context.Context, tenantID string, budget *api.Budget, actor string, callback func(res *api.BudgetResource) error) (*api.BudgetResource, StoreError)
	UpdateBudget(ctx context.Context, tenantID, id string, budget *api.Budget, actor string, callback func(previousLimit int64, res *api.BudgetResource) error) (*api.BudgetResource, int64, StoreError)
	DeleteBudget(ctx context.Context, tenantID, id string, callback func() error) StoreError

	ListBudgetPolicies(ctx context.Context, tenantID string, pg Pagination) (*api.Listing[api.BudgetPolicyResource], StoreError)
	GetBudgetPolicy(ctx context.Context, tenantID, id string) (*api.BudgetPolicyResource, StoreError)
	CreateBudgetPolicy(ctx context.Context, tenantID string, policy *api.BudgetPolicy, actor string) (*api.BudgetPolicyResource, StoreError)
	UpdateBudgetPolicy(ctx context.Context, tenantID, id string, policy *api.BudgetPolicy, actor string) (*api.BudgetPolicyResource, StoreError)
	DeleteBudgetPolicy(ctx context.Context, tenantID, id string) StoreError

	FindPoliciesWithRates(ctx context.Context, tenantID string, identity api.Identity) ([]PolicyWithRates, StoreError)
	FindPoliciesForBudget(ctx context.Context, tenantID, budgetID string) ([]api.BudgetPolicyResource, StoreError)

	RenewDueBudgets(ctx context.Context, now time.Time, limit int, fn RenewalFunc) (int, StoreError)
	ListChargeTargets(ctx context.Context, tenantID, budgetID string) ([]ChargeTarget, StoreError)
	SumBudgetCharges(ctx context.Context, tenantID, budgetID string, from, to time.Time) (int64, StoreError)
	SumBudgetChargesForUser(ctx context.Context, tenantID, budgetID, user string, from, to time.Time) (int64, StoreError)

	SettleUsage(ctx context.Context, record *UsageRecord, charges []UsageCharge) ([]string, StoreError)
	QueryUsage(ctx context.Context, tenantID string, query *api.UsageQuery) (*api.UsageResult, StoreError)
	DeleteAllUsage(ctx context.Context, tenantID string) (int64, StoreError)
}

type KeyStore interface {
	SetKey(ctx context.Context, tenantID, key string, value string) StoreError
	GetKey(ctx context.Context, tenantID, key string) (string, StoreError)
	DeleteKey(ctx context.Context, tenantID, key string) StoreError
	DecrKey(ctx context.Context, tenantID, key string, value int64) (int64, StoreError)
}

type Pagination struct {
	Limit  int
	Offset int
}

// BudgetRenewal carries one due budget through its renewal: the budget, the
// completed period whose spend feeds the new balance, and that spend summed
// from the usage ledger.
type BudgetRenewal struct {
	Budget api.BudgetResource
	// PrevPeriodStart and PrevPeriodEnd bound the completed period,
	// half-open [PrevPeriodStart, PrevPeriodEnd). When several boundaries
	// were missed (pod outage, idle budget), this is the most recently
	// completed period, not each missed one replayed.
	PrevPeriodStart time.Time
	PrevPeriodEnd   time.Time
	// PrevSpent is the BU charged to this budget within the completed
	// period, from the usage ledger. It feeds the new period's opening
	// balance (rollover carry, overage deduction).
	PrevSpent int64
	// CurrentSpent is the BU already charged within the new period before
	// the renewal processes the boundary (ingest does not wait for the
	// renewal loop). The refill must subtract it: a plain SET to the
	// opening balance would erase those charges from the counter.
	CurrentSpent int64
}

// RenewalFunc applies one budget's renewal (Redis balance refill and
// admission flag recompute). It runs inside the renewal's database
// transaction, after PrevSpent has been computed and before the budget's
// next_renewal_at is advanced: its Redis writes precede the commit, so a
// crash after the callback but before the commit leaves the claim
// un-advanced and the renewal is retried — deterministically, since the new
// balance is derived from the closed period's ledger — rather than skipped
// with a stale balance behind an advanced claim.
type RenewalFunc func(ctx context.Context, renewal *BudgetRenewal) error

// PolicyWithRates is one budget policy joined with its rate's items — the
// single-round-trip result of policy resolution (budget_policies JOIN
// rates), so per-event accounting does not pay a query per policy.
type PolicyWithRates struct {
	Policy       api.BudgetPolicyResource
	Items        []api.RateItem
	OverageItems []api.RateItem
}

// ChargeTarget is one (identity, resource) pair that has been charged
// against a budget — the unit of admission-flag recompute after a budget's
// balance changes other than through a usage event (renewal, reconciliation).
type ChargeTarget struct {
	Identity api.Identity
	Resource map[string]string
}

type UsageRecord struct {
	ID         int64             `json:"id"`
	TenantID   string            `json:"tenant_id"`
	EventID    string            `json:"event_id"`
	RequestID  string            `json:"request_id"`
	Timestamp  time.Time         `json:"timestamp"`
	Identity   map[string]any    `json:"identity"`
	Resource   map[string]string `json:"resource"`
	Usage      map[string]int64  `json:"usage"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type UsageCharge struct {
	UsageID         int64            `json:"usage_id"`
	BudgetRef       string           `json:"budget_ref"`
	RateRef         string           `json:"rate_ref"`
	BUCost          int64            `json:"bu_cost"`
	BUCostBreakdown map[string]int64 `json:"bu_cost_breakdown,omitempty"`
}
