package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/opendatahub-io/ai-metering-service/internal/admission"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
	"github.com/opendatahub-io/ai-metering-service/internal/store"
)

func otlpPayload(records ...api.LogRecord) api.ExportLogsServiceRequest {
	return api.ExportLogsServiceRequest{
		ResourceLogs: []api.ResourceLogs{{
			Resource: api.OTLPResource{
				Attributes: []api.OTLPKeyValue{
					{Key: "service.name", Value: api.OTLPAnyValue{StringValue: "praxis"}},
					{Key: "service.instance.id", Value: api.OTLPAnyValue{StringValue: "pod-0"}},
				},
			},
			ScopeLogs: []api.ScopeLogs{{LogRecords: records}},
		}},
	}
}

func otlpRecord(requestID, user, tenant string, inputTokens int64) api.LogRecord {
	return api.LogRecord{
		TimeUnixNano: "1732804325123000000",
		SeverityText: "INFO",
		Body:         api.OTLPAnyValue{StringValue: "inference_usage"},
		Attributes: []api.OTLPKeyValue{
			{Key: "request_id", Value: api.OTLPAnyValue{StringValue: requestID}},
			{Key: "identity.user", Value: api.OTLPAnyValue{StringValue: user}},
			{Key: "identity.tenant", Value: api.OTLPAnyValue{StringValue: tenant}},
			{Key: "identity.groups", Value: api.OTLPAnyValue{ArrayValue: &api.OTLPArrayValue{
				Values: []api.OTLPAnyValue{{StringValue: "team"}},
			}}},
			{Key: "resource.model", Value: api.OTLPAnyValue{StringValue: "m1"}},
			{Key: "usage.input_tokens", Value: api.OTLPAnyValue{IntValue: json.RawMessage(fmt.Sprintf(`"%d"`, inputTokens))}},
		},
	}
}

func ingestLogs(t *testing.T, fs *fakeStore, kv *fakeKV, payload api.ExportLogsServiceRequest) (int, []byte) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/logs", NewEventsHandler(fs, kv).IngestLogs)

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/logs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestIngestLogs_SingleRecord(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	fs := &fakeStore{
		policies: []store.PolicyWithRates{
			paired(api.BudgetPolicyResource{Spec: api.BudgetPolicy{
				BudgetRef: "b1",
				RateRef:   "r1",
				Subjects:  []api.Subject{{Kind: api.SubjectKindUser, Name: "alice"}},
			}}, []api.RateItem{{Resource: resource, Costs: map[string]int64{"input_tokens": 2}}}),
		},
		chargeInserted: []bool{true},
	}
	kv := newFakeKV(1000)

	payload := otlpPayload(otlpRecord("req-1", "alice", "acme-corp", 10))
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d", code, http.StatusOK)
	}
	if kv.decrCalls != 1 {
		t.Errorf("DecrKey calls = %d, want 1", kv.decrCalls)
	}

	userKey := admission.BuildAdmissionKey("acme-corp", api.Subject{Kind: api.SubjectKindUser, Name: "alice"}, resource, "")
	if got := kv.set[userKey]; got != string(admission.StateAllow) {
		t.Errorf("user flag = %q, want allow", got)
	}
}

func TestIngestLogs_MultipleRecords(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	fs := &fakeStore{
		policies: []store.PolicyWithRates{
			paired(api.BudgetPolicyResource{Spec: api.BudgetPolicy{
				BudgetRef: "b1",
				RateRef:   "r1",
				Subjects:  []api.Subject{{Kind: api.SubjectKindUser, Name: "alice"}},
			}}, []api.RateItem{{Resource: resource, Costs: map[string]int64{"input_tokens": 2}}}),
		},
		chargeInserted: []bool{true, true},
	}
	kv := newFakeKV(1000)

	payload := otlpPayload(
		otlpRecord("req-1", "alice", "acme-corp", 10),
		otlpRecord("req-2", "alice", "acme-corp", 5),
	)
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d", code, http.StatusOK)
	}
	if kv.decrCalls != 2 {
		t.Errorf("DecrKey calls = %d, want 2 (one per record)", kv.decrCalls)
	}
}

func TestIngestLogs_InvalidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/logs", NewEventsHandler(&fakeStore{}, newFakeKV(0)).IngestLogs)

	req := httptest.NewRequest(http.MethodPost, "/logs", bytes.NewReader([]byte(`not json`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestIngestLogs_BadRecordContinuesProcessing(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	fs := &fakeStore{
		policies: []store.PolicyWithRates{
			paired(api.BudgetPolicyResource{Spec: api.BudgetPolicy{
				BudgetRef: "b1",
				RateRef:   "r1",
				Subjects:  []api.Subject{{Kind: api.SubjectKindUser, Name: "alice"}},
			}}, []api.RateItem{{Resource: resource, Costs: map[string]int64{"input_tokens": 2}}}),
		},
		chargeInserted: []bool{true},
	}
	kv := newFakeKV(1000)

	badRecord := api.LogRecord{
		Attributes: []api.OTLPKeyValue{
			{Key: "identity.user", Value: api.OTLPAnyValue{StringValue: "alice"}},
			// missing tenant and request_id
		},
	}
	goodRecord := otlpRecord("req-1", "alice", "acme-corp", 10)

	payload := otlpPayload(badRecord, goodRecord)
	code, body := ingestLogs(t, fs, kv, payload)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d (good record should still process)", code, http.StatusOK)
	}
	if kv.decrCalls != 1 {
		t.Errorf("DecrKey calls = %d, want 1 (only the good record)", kv.decrCalls)
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	ps, ok := resp["partialSuccess"].(map[string]any)
	if !ok {
		t.Fatalf("expected partialSuccess in response, got %v", resp)
	}
	if got := int(ps["rejectedLogRecords"].(float64)); got != 1 {
		t.Errorf("rejectedLogRecords = %d, want 1", got)
	}
}

func TestIngestLogs_AllRecordsFail(t *testing.T) {
	fs := &fakeStore{}
	kv := newFakeKV(0)

	badRecord := api.LogRecord{
		Attributes: []api.OTLPKeyValue{
			{Key: "identity.user", Value: api.OTLPAnyValue{StringValue: "alice"}},
		},
	}
	payload := otlpPayload(badRecord)
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d (all records failed conversion)", code, http.StatusBadRequest)
	}
}

func TestIngestLogs_TransientFailureReturns503(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	fs := &fakeStore{
		policies: []store.PolicyWithRates{
			paired(api.BudgetPolicyResource{Spec: api.BudgetPolicy{
				BudgetRef: "b1",
				RateRef:   "r1",
				Subjects:  []api.Subject{{Kind: api.SubjectKindUser, Name: "alice"}},
			}}, []api.RateItem{{Resource: resource, Costs: map[string]int64{"input_tokens": 2}}}),
		},
		settleErr: store.NewErrInternal("settle", fmt.Errorf("connection refused")),
	}
	kv := newFakeKV(1000)

	payload := otlpPayload(otlpRecord("req-1", "alice", "acme-corp", 10))
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d (transient failure should be retryable)", code, http.StatusServiceUnavailable)
	}
}

func TestIngestLogs_EmptyPayload(t *testing.T) {
	fs := &fakeStore{}
	kv := newFakeKV(0)

	payload := api.ExportLogsServiceRequest{}
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusOK {
		t.Errorf("status = %d, want %d (empty is not an error)", code, http.StatusOK)
	}
}

func TestIngestLogs_UserAllocation(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	fs := &fakeStore{
		policies: []store.PolicyWithRates{
			paired(api.BudgetPolicyResource{Spec: api.BudgetPolicy{
				BudgetRef: "b1",
				RateRef:   "r1",
				Subjects:  []api.Subject{{Kind: api.SubjectKindGroup, Name: "team"}},
				Options:   &api.PolicyOptions{Allocation: api.AllocationUser},
			}}, []api.RateItem{{Resource: resource, Costs: map[string]int64{"input_tokens": 2}}}),
		},
		chargeInserted: []bool{true},
		budget: &api.BudgetResource{
			Metadata: api.Metadata{ID: "b1", TenantID: "acme-corp"},
			Spec:     api.Budget{Limit: 500, PeriodStart: time.Now().UTC().AddDate(0, 0, -1), PeriodDuration: "P1M"},
		},
	}
	kv := newFakeKV(500)

	payload := otlpPayload(otlpRecord("req-1", "alice", "acme-corp", 10))
	code, _ := ingestLogs(t, fs, kv, payload)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want %d", code, http.StatusOK)
	}

	wantKey := admission.BuildUserBalanceKey("acme-corp", "b1", "alice")
	if len(kv.decrKeys) == 0 || kv.decrKeys[0] != wantKey {
		t.Errorf("decremented key = %v, want per-user key %q", kv.decrKeys, wantKey)
	}
}
