package admission

import (
	"context"
	"testing"
	"time"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

func TestRenewal_ReconcileRebuildsAfterRedisLoss(t *testing.T) {
	// The repair path: Redis loses a budget's derived state (flush,
	// failover) — absent keys would read as "no budget applies", i.e.
	// unlimited. The reconcile loop rebuilds the balance and flags from
	// the ledger.
	rf := harness.NewRenewalFixture(t, "renewal-reconcile", "drain", 300, nil, false)

	// Cost 600 charged in the current period: balance -300, flag deny.
	rf.IngestAt(t, "evt-renewal-reconcile-001", time.Now().UTC(), 200)
	rf.ExpectBalance(t, -300)
	rf.ExpectFlag(t, "deny")

	// Simulate the loss: drop the derived state, leave the ledger intact.
	deleted, err := rf.Client.Del(context.Background(), rf.BalanceKey, rf.FlagKey()).Result()
	if err != nil || deleted != 2 {
		t.Fatalf("drop derived state: deleted=%d err=%v", deleted, err)
	}

	harness.WaitForReconcile(t, harness.GetRenewalHealth(t).LastReconcileAt)
	rf.ExpectBalance(t, -300) // rebuilt: opening 300 - current spend 600
	rf.ExpectFlag(t, "deny")
}
