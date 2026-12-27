package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager"
	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/models"
	"github.com/gin-gonic/gin"
)

const (
	errorKey        = "error"
	maxWebhookBytes = 8 << 20
)

func applyRoutes(r *gin.Engine) {
	r.GET("/health", func(c *gin.Context) {
		c.String(http.StatusOK, "OK")
	})

	apiV1 := r.Group("/api/v1")
	v1(apiV1)
}

func v1(group *gin.RouterGroup) {
	group.POST("/webhooks/alertmanager", v1ReceiveWebhook)
}

func v1ReceiveWebhook(c *gin.Context) {
	receiver, ok := c.MustGet("AlertManagerReceiver").(*alertmanager.Receiver)
	if !ok {
		slog.Error("Failed to get AlertManager receiver from context")
		c.JSON(http.StatusInternalServerError, gin.H{errorKey: "internal server error"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxWebhookBytes))
	if err != nil {
		status := http.StatusBadRequest
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		c.JSON(status, gin.H{errorKey: err.Error()})
		return
	}
	var webhook models.Webhook
	if err := json.Unmarshal(body, &webhook); err != nil {
		slog.Error("Failed to bind AlertManager webhook JSON", "error", err.Error())
		c.JSON(http.StatusBadRequest, gin.H{errorKey: err.Error()})
		return
	}
	switch models.AlertStatus(webhook.Status) {
	case models.AlertStatusFiring, models.AlertStatusResolved:
	default:
		slog.Error("Invalid AlertManager webhook status", "status", webhook.Status)
		c.JSON(http.StatusBadRequest, gin.H{errorKey: "status must be firing or resolved"})
		return
	}
	webhook.RawBody = body
	receiver.Dispatch(&webhook)
	c.JSON(http.StatusOK, gin.H{"status": "accepted"})
}
