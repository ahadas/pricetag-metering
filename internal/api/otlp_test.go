package api

import (
	"encoding/json"
	"fmt"
	"testing"
)

func intValue(n int64) OTLPAnyValue {
	return OTLPAnyValue{IntValue: json.RawMessage(fmt.Sprintf(`"%d"`, n))}
}

func TestLogRecordToCloudEvent_BasicConversion(t *testing.T) {
	record := LogRecord{
		TimeUnixNano: "1732804325123000000",
		SeverityText: "INFO",
		Body:         OTLPAnyValue{StringValue: "inference_usage"},
		Attributes: []OTLPKeyValue{
			{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-abc123"}},
			{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
			{Key: "identity.organization", Value: OTLPAnyValue{StringValue: "research"}},
			{Key: "identity.groups", Value: OTLPAnyValue{ArrayValue: &OTLPArrayValue{
				Values: []OTLPAnyValue{
					{StringValue: "engineering"},
					{StringValue: "ml-team"},
				},
			}}},
			{Key: "resource.model", Value: OTLPAnyValue{StringValue: "claude-sonnet-5-5"}},
			{Key: "resource.provider", Value: OTLPAnyValue{StringValue: "anthropic"}},
			{Key: "usage.input_tokens", Value: intValue(312)},
			{Key: "usage.output_tokens", Value: intValue(87)},
		},
	}
	resource := OTLPResource{
		Attributes: []OTLPKeyValue{
			{Key: "service.name", Value: OTLPAnyValue{StringValue: "praxis"}},
			{Key: "service.instance.id", Value: OTLPAnyValue{StringValue: "praxis-pod-abc-0"}},
		},
	}

	event, err := LogRecordToCloudEvent(record, resource)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if event.SpecVersion != "1.0" {
		t.Errorf("specversion = %q, want 1.0", event.SpecVersion)
	}
	if event.Source != "praxis/praxis-pod-abc-0" {
		t.Errorf("source = %q, want praxis/praxis-pod-abc-0", event.Source)
	}
	if event.Type != "io.opendatahub.aigateway.usage.v1" {
		t.Errorf("type = %q, want io.opendatahub.aigateway.usage.v1", event.Type)
	}
	if event.Data.Identity.User != "alice" {
		t.Errorf("user = %q, want alice", event.Data.Identity.User)
	}
	if event.Data.Identity.Tenant != "acme-corp" {
		t.Errorf("tenant = %q, want acme-corp", event.Data.Identity.Tenant)
	}
	if event.Data.Identity.Organization != "research" {
		t.Errorf("organization = %q, want research", event.Data.Identity.Organization)
	}
	if len(event.Data.Identity.Groups) != 2 || event.Data.Identity.Groups[0] != "engineering" {
		t.Errorf("groups = %v, want [engineering ml-team]", event.Data.Identity.Groups)
	}
	if event.Data.Resource["model"] != "claude-sonnet-5-5" {
		t.Errorf("resource.model = %q, want claude-sonnet-5-5", event.Data.Resource["model"])
	}
	if event.Data.Resource["provider"] != "anthropic" {
		t.Errorf("resource.provider = %q, want anthropic", event.Data.Resource["provider"])
	}
	if event.Data.Usage["input_tokens"] != 312 {
		t.Errorf("usage.input_tokens = %d, want 312", event.Data.Usage["input_tokens"])
	}
	if event.Data.Usage["output_tokens"] != 87 {
		t.Errorf("usage.output_tokens = %d, want 87", event.Data.Usage["output_tokens"])
	}
	if event.Data.RequestID != "req-abc123" {
		t.Errorf("request_id = %q, want req-abc123", event.Data.RequestID)
	}
	if event.Time.IsZero() {
		t.Error("event time should not be zero")
	}
}

func TestLogRecordToCloudEvent_DeterministicEventID(t *testing.T) {
	record := LogRecord{
		TimeUnixNano: "1732804325123000000",
		Attributes: []OTLPKeyValue{
			{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-abc123"}},
			{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
		},
	}

	event1, _ := LogRecordToCloudEvent(record, OTLPResource{})
	event2, _ := LogRecordToCloudEvent(record, OTLPResource{})

	if event1.ID != event2.ID {
		t.Errorf("same input produced different IDs: %q vs %q", event1.ID, event2.ID)
	}
	if event1.ID == "" {
		t.Error("event ID should not be empty")
	}
	if len(event1.ID) < 5 || event1.ID[:5] != "otel-" {
		t.Errorf("event ID should start with otel-, got %q", event1.ID)
	}
}

func TestLogRecordToCloudEvent_DifferentInputsDifferentIDs(t *testing.T) {
	makeRecord := func(requestID, timeNano string) LogRecord {
		return LogRecord{
			TimeUnixNano: timeNano,
			Attributes: []OTLPKeyValue{
				{Key: "request_id", Value: OTLPAnyValue{StringValue: requestID}},
				{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
				{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
			},
		}
	}

	tests := []struct {
		name string
		a, b LogRecord
	}{
		{"different request_id", makeRecord("req-1", "100"), makeRecord("req-2", "100")},
		{"different timestamp", makeRecord("req-1", "100"), makeRecord("req-1", "200")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e1, _ := LogRecordToCloudEvent(tt.a, OTLPResource{})
			e2, _ := LogRecordToCloudEvent(tt.b, OTLPResource{})
			if e1.ID == e2.ID {
				t.Errorf("expected different event IDs, both = %q", e1.ID)
			}
		})
	}
}

func TestLogRecordToCloudEvent_MissingRequired(t *testing.T) {
	tests := []struct {
		name  string
		attrs []OTLPKeyValue
	}{
		{
			"missing tenant",
			[]OTLPKeyValue{
				{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
				{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			},
		},
		{
			"missing user",
			[]OTLPKeyValue{
				{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
				{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
			},
		},
		{
			"missing request_id",
			[]OTLPKeyValue{
				{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
				{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record := LogRecord{TimeUnixNano: "100", Attributes: tt.attrs}
			_, err := LogRecordToCloudEvent(record, OTLPResource{})
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLogRecordToCloudEvent_ExtraAttributesPassThrough(t *testing.T) {
	record := LogRecord{
		TimeUnixNano: "1732804325123000000",
		Attributes: []OTLPKeyValue{
			{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
			{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
			{Key: "subscription", Value: OTLPAnyValue{StringValue: "gold"}},
		},
	}
	event, err := LogRecordToCloudEvent(record, OTLPResource{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if event.Data.Attributes["subscription"] != "gold" {
		t.Errorf("attribute subscription = %q, want gold", event.Data.Attributes["subscription"])
	}
}

func TestLogRecordToCloudEvent_NoExtraAttributes(t *testing.T) {
	record := LogRecord{
		TimeUnixNano: "1732804325123000000",
		Attributes: []OTLPKeyValue{
			{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
			{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
		},
	}
	event, err := LogRecordToCloudEvent(record, OTLPResource{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if event.Data.Attributes != nil {
		t.Errorf("expected nil attributes, got %v", event.Data.Attributes)
	}
}

func TestOTLPAnyValue_AsInt64(t *testing.T) {
	tests := []struct {
		name string
		val  OTLPAnyValue
		want int64
	}{
		{"quoted string", intValue(312), 312},
		{"bare number", OTLPAnyValue{IntValue: json.RawMessage(`312`)}, 312},
		{"zero", intValue(0), 0},
		{"large", intValue(1000000), 1000000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.val.AsInt64()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestOTLPAnyValue_AsInt64_NilValue(t *testing.T) {
	v := OTLPAnyValue{}
	_, err := v.AsInt64()
	if err == nil {
		t.Fatal("expected error for nil IntValue")
	}
}

func TestOTLPAnyValue_AsString(t *testing.T) {
	boolTrue := true
	boolFalse := false
	dbl := 3.14
	tests := []struct {
		name string
		val  OTLPAnyValue
		want string
	}{
		{"string value", OTLPAnyValue{StringValue: "hello"}, "hello"},
		{"int value", intValue(42), "42"},
		{"double value", OTLPAnyValue{DoubleValue: &dbl}, "3.14"},
		{"bool true", OTLPAnyValue{BoolValue: &boolTrue}, "true"},
		{"bool false", OTLPAnyValue{BoolValue: &boolFalse}, "false"},
		{"empty", OTLPAnyValue{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.val.AsString(); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOTLPAnyValue_AsStringSlice(t *testing.T) {
	v := OTLPAnyValue{ArrayValue: &OTLPArrayValue{
		Values: []OTLPAnyValue{
			{StringValue: "a"},
			{StringValue: "b"},
		},
	}}
	got := v.AsStringSlice()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("got %v, want [a b]", got)
	}
}

func TestOTLPAnyValue_AsStringSlice_Nil(t *testing.T) {
	v := OTLPAnyValue{}
	if got := v.AsStringSlice(); got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func TestLogRecordToCloudEvent_SourceFormats(t *testing.T) {
	base := []OTLPKeyValue{
		{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
		{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
		{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
	}
	record := LogRecord{TimeUnixNano: "100", Attributes: base}

	tests := []struct {
		name     string
		resource OTLPResource
		want     string
	}{
		{
			"name and instance",
			OTLPResource{Attributes: []OTLPKeyValue{
				{Key: "service.name", Value: OTLPAnyValue{StringValue: "praxis"}},
				{Key: "service.instance.id", Value: OTLPAnyValue{StringValue: "pod-0"}},
			}},
			"praxis/pod-0",
		},
		{
			"name only",
			OTLPResource{Attributes: []OTLPKeyValue{
				{Key: "service.name", Value: OTLPAnyValue{StringValue: "praxis"}},
			}},
			"praxis",
		},
		{
			"empty resource",
			OTLPResource{},
			"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event, err := LogRecordToCloudEvent(record, tt.resource)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if event.Source != tt.want {
				t.Errorf("source = %q, want %q", event.Source, tt.want)
			}
		})
	}
}

func TestLogRecordToCloudEvent_ObservedTimeFallback(t *testing.T) {
	base := []OTLPKeyValue{
		{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
		{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
		{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
	}

	tests := []struct {
		name             string
		timeUnixNano     string
		observedTimeNano string
		wantNano         string
	}{
		{"primary timestamp", "100", "200", "100"},
		{"fallback to observed", "", "200", "200"},
		{"zero primary falls back", "0", "200", "200"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record := LogRecord{
				TimeUnixNano:         tt.timeUnixNano,
				ObservedTimeUnixNano: tt.observedTimeNano,
				Attributes:           base,
			}
			e1, err := LogRecordToCloudEvent(record, OTLPResource{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			record2 := LogRecord{
				TimeUnixNano:         tt.wantNano,
				ObservedTimeUnixNano: "",
				Attributes:           base,
			}
			e2, err := LogRecordToCloudEvent(record2, OTLPResource{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if e1.Time != e2.Time {
				t.Errorf("time = %v, want %v", e1.Time, e2.Time)
			}
			if e1.ID != e2.ID {
				t.Errorf("event ID = %q, want %q (same timestamp should produce same ID)", e1.ID, e2.ID)
			}
		})
	}
}

func TestLogRecordToCloudEvent_MissingTimestamp(t *testing.T) {
	record := LogRecord{
		Attributes: []OTLPKeyValue{
			{Key: "request_id", Value: OTLPAnyValue{StringValue: "req-1"}},
			{Key: "identity.user", Value: OTLPAnyValue{StringValue: "alice"}},
			{Key: "identity.tenant", Value: OTLPAnyValue{StringValue: "acme-corp"}},
		},
	}
	_, err := LogRecordToCloudEvent(record, OTLPResource{})
	if err == nil {
		t.Fatal("expected error for missing timestamps")
	}
}
