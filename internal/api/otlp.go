package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ExportLogsServiceRequest is the top-level OTLP JSON log export payload.
type ExportLogsServiceRequest struct {
	ResourceLogs []ResourceLogs `json:"resourceLogs"`
}

type ResourceLogs struct {
	Resource  OTLPResource `json:"resource"`
	ScopeLogs []ScopeLogs  `json:"scopeLogs"`
}

type OTLPResource struct {
	Attributes []OTLPKeyValue `json:"attributes"`
}

type ScopeLogs struct {
	LogRecords []LogRecord `json:"logRecords"`
}

type LogRecord struct {
	TimeUnixNano         string         `json:"timeUnixNano"`
	ObservedTimeUnixNano string         `json:"observedTimeUnixNano"`
	SeverityText         string         `json:"severityText"`
	Body                 OTLPAnyValue   `json:"body"`
	Attributes           []OTLPKeyValue `json:"attributes"`
}

type OTLPKeyValue struct {
	Key   string       `json:"key"`
	Value OTLPAnyValue `json:"value"`
}

// OTLPAnyValue represents the protobuf AnyValue oneof. Only one field is set.
// IntValue uses json.RawMessage to accept both string ("312") and number (312)
// encodings — the protobuf JSON spec says string, but many producers send numbers.
type OTLPAnyValue struct {
	StringValue string          `json:"stringValue,omitempty"`
	IntValue    json.RawMessage `json:"intValue,omitempty"`
	DoubleValue *float64        `json:"doubleValue,omitempty"`
	BoolValue   *bool           `json:"boolValue,omitempty"`
	ArrayValue  *OTLPArrayValue `json:"arrayValue,omitempty"`
}

type OTLPArrayValue struct {
	Values []OTLPAnyValue `json:"values"`
}

func (v OTLPAnyValue) AsString() string {
	if v.StringValue != "" {
		return v.StringValue
	}
	if v.IntValue != nil {
		if n, err := v.AsInt64(); err == nil {
			return strconv.FormatInt(n, 10)
		}
	}
	if v.DoubleValue != nil {
		return strconv.FormatFloat(*v.DoubleValue, 'f', -1, 64)
	}
	if v.BoolValue != nil {
		return strconv.FormatBool(*v.BoolValue)
	}
	return ""
}

func (v OTLPAnyValue) AsInt64() (int64, error) {
	if v.IntValue == nil {
		return 0, fmt.Errorf("not an int value")
	}
	raw := strings.Trim(string(v.IntValue), `"`)
	return strconv.ParseInt(raw, 10, 64)
}

func (v OTLPAnyValue) AsStringSlice() []string {
	if v.ArrayValue == nil {
		return nil
	}
	out := make([]string, 0, len(v.ArrayValue.Values))
	for _, item := range v.ArrayValue.Values {
		if s := item.AsString(); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// resourceAttr extracts a string attribute from OTLP resource attributes.
func resourceAttr(attrs []OTLPKeyValue, key string) string {
	for _, kv := range attrs {
		if kv.Key == key {
			return kv.Value.AsString()
		}
	}
	return ""
}

// LogRecordToCloudEvent converts an OTLP log record into a CloudEvent by
// extracting the dot-prefixed attributes the ADR defines:
//   - identity.*  → CloudEventData.Identity
//   - resource.*  → CloudEventData.Resource
//   - usage.*     → CloudEventData.Usage
//   - request_id  → CloudEventData.RequestID
//
// The event ID is derived deterministically from tenant + request_id +
// timestamp so the same log record always produces the same dedup key.
// The source is built from the OTLP resource's service.name and
// service.instance.id.
func LogRecordToCloudEvent(record LogRecord, resource OTLPResource) (*CloudEvent, error) {
	identity := Identity{}
	resourceMap := make(map[string]string)
	usageMap := make(map[string]int64)
	attributes := make(map[string]string)
	requestID := ""

	for _, kv := range record.Attributes {
		key := kv.Key
		switch {
		case key == "request_id":
			requestID = kv.Value.AsString()
		case strings.HasPrefix(key, "identity."):
			field := key[len("identity."):]
			switch field {
			case "user":
				identity.User = kv.Value.AsString()
			case "groups":
				identity.Groups = kv.Value.AsStringSlice()
			case "organization":
				identity.Organization = kv.Value.AsString()
			case "tenant":
				identity.Tenant = kv.Value.AsString()
			}
		case strings.HasPrefix(key, "resource."):
			field := key[len("resource."):]
			resourceMap[field] = kv.Value.AsString()
		case strings.HasPrefix(key, "usage."):
			field := key[len("usage."):]
			n, err := kv.Value.AsInt64()
			if err != nil {
				return nil, fmt.Errorf("usage.%s: %w", field, err)
			}
			usageMap[field] = n
		default:
			if s := kv.Value.AsString(); s != "" {
				attributes[key] = s
			}
		}
	}

	if identity.Tenant == "" {
		return nil, fmt.Errorf("missing identity.tenant attribute")
	}
	if identity.User == "" {
		return nil, fmt.Errorf("missing identity.user attribute")
	}
	if requestID == "" {
		return nil, fmt.Errorf("missing request_id attribute")
	}

	tsNano := record.TimeUnixNano
	if tsNano == "" || tsNano == "0" {
		tsNano = record.ObservedTimeUnixNano
	}
	if tsNano == "" || tsNano == "0" {
		return nil, fmt.Errorf("missing timestamp: both timeUnixNano and observedTimeUnixNano are absent or zero")
	}
	nanos, err := strconv.ParseInt(tsNano, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse timestamp: %w", err)
	}
	eventTime := time.Unix(0, nanos).UTC()

	eventID := deriveEventID(identity.Tenant, requestID, tsNano)

	serviceName := resourceAttr(resource.Attributes, "service.name")
	instanceID := resourceAttr(resource.Attributes, "service.instance.id")
	source := serviceName
	if instanceID != "" {
		source = serviceName + "/" + instanceID
	}

	var attrs map[string]string
	if len(attributes) > 0 {
		attrs = attributes
	}

	return &CloudEvent{
		SpecVersion: "1.0",
		ID:          eventID,
		Source:      source,
		Type:        "io.opendatahub.aigateway.usage.v1",
		Time:        eventTime,
		Data: CloudEventData{
			RequestID:  requestID,
			Identity:   identity,
			Resource:   resourceMap,
			Usage:      usageMap,
			Attributes: attrs,
		},
	}, nil
}

func deriveEventID(tenant, requestID, timeUnixNano string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s", tenant, requestID, timeUnixNano)
	return fmt.Sprintf("otel-%x", h.Sum(nil)[:16])
}
