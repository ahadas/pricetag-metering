package handler

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

// IngestLogs accepts an OTLP JSON log export payload, converts each log
// record into a CloudEvent, and processes it through the same accounting
// pipeline as /events. Each log record is independent — a failure in one
// does not prevent processing of the rest.
func (h *EventsHandler) IngestLogs(c *gin.Context) {
	var req api.ExportLogsServiceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, api.NewError(api.ErrBadRequest, err.Error()))
		return
	}

	var processed, rejected, transientErrors int
	for _, rl := range req.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, record := range sl.LogRecords {
				event, err := api.LogRecordToCloudEvent(record, rl.Resource)
				if err != nil {
					log.Printf("otel log conversion: %v", err)
					rejected++
					continue
				}
				if err := validateEvent(event); err != nil {
					log.Printf("otel log validation: %v", err)
					rejected++
					continue
				}
				if err := h.processEvent(c.Request.Context(), event); err != nil {
					log.Printf("otel log processing for event %s: %v", event.ID, err)
					transientErrors++
					continue
				}
				processed++
			}
		}
	}

	if transientErrors > 0 {
		c.JSON(http.StatusServiceUnavailable, api.NewError(api.ErrInternal, "transient processing failures, retry"))
		return
	}
	if processed == 0 && rejected > 0 {
		c.JSON(http.StatusBadRequest, api.NewError(api.ErrBadRequest, "all log records failed conversion"))
		return
	}
	if rejected > 0 {
		c.JSON(http.StatusOK, gin.H{
			"partialSuccess": gin.H{
				"rejectedLogRecords": rejected,
				"errorMessage":       "some log records failed conversion or validation",
			},
		})
		return
	}
	c.Status(http.StatusOK)
}
