package handler

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *OpenAIGatewayHandler) rhVideoRead(c *gin.Context, k *service.APIKey) {
	if c.Request.Method != http.MethodGet {
		h.errorResponse(c, 405, "invalid_request_error", "Video task cancellation is not available")
		return
	}
	t, err := h.gatewayService.RHVideo.Get(c.Request.Context(), k, c.Param("task_id"))
	h.writeRHVideo(c, t, err)
}

func (h *OpenAIGatewayHandler) rhVideoPreflight(c *gin.Context, k *service.APIKey, model string, body []byte) bool {
	if k.GroupID == nil || !slices.Contains(k.Group.ModelAllowlist.Models, model) {
		h.errorResponse(c, 403, "permission_error", "Model not enabled for this video group")
		return true
	}
	idem := c.GetHeader("Idempotency-Key")
	if len(idem) > 128 || strings.TrimSpace(idem) != idem || len(c.Request.Header.Values("Idempotency-Key")) > 1 {
		h.errorResponse(c, 400, "invalid_request_error", "Supply one Idempotency-Key of at most 128 bytes")
		return true
	}
	if !k.CheckVideoQuote(idem, body) {
		h.errorResponse(c, 403, "permission_error", "Video request or pricing changed. Confirm a new quote.")
		return true
	}
	t, err := h.gatewayService.RHVideo.Replay(c.Request.Context(), k, idem, body)
	if err != nil || t != nil {
		h.writeRHVideo(c, t, err)
		return true
	}
	return false
}

func (h *OpenAIGatewayHandler) writeRHVideo(c *gin.Context, t *service.RHVideoTask, err error) {
	c.Header("Cache-Control", "private, no-store")
	if err != nil || t == nil {
		var invalid *service.GrokMediaInputValidationError
		switch {
		case errors.As(err, &invalid):
			h.errorResponse(c, 400, "invalid_request_error", invalid.Reason)
		case errors.Is(err, service.ErrRHVideoNotFound):
			h.errorResponse(c, 404, "not_found_error", "Video task not found")
		case errors.Is(err, service.ErrRHVideoConflict):
			h.errorResponse(c, 409, "idempotency_error", "Idempotency-Key already used for a different request")
		case errors.Is(err, service.ErrRHVideoLimit):
			h.errorResponse(c, 429, "rate_limit_error", "Too many pending video tasks")
		case errors.Is(err, service.ErrRHVideoBalance):
			h.errorResponse(c, 402, "insufficient_balance", "Insufficient balance for the temporary video hold")
		case errors.Is(err, service.ErrRHVideoUnsupported):
			h.errorResponse(c, 403, "permission_error", "Video generation requires a metered balance group with positive multiplier and no separate spending limits")
		default:
			h.errorResponse(c, 503, "video_unavailable", "Video channel unavailable")
		}
		return
	}
	// Explicitly project user-visible fields. Never return a raw task, even on errors.
	out := gin.H{"id": t.ID, "model": t.Model, "status": t.Status, "created_at": t.CreatedAt.Unix(), "duration": t.DurationSeconds, "resolution": t.Resolution}
	switch t.Status {
	case "succeeded":
		// Keep the legacy *_usd fields as wallet aliases for existing clients.
		out["usage"] = gin.H{"cost_balance": t.ActualCost, "cost_usd": t.ActualCost}
		if t.VideoURL != "" && time.Since(t.UpdatedAt) < 24*time.Hour {
			out["content"] = gin.H{"video_url": t.VideoURL}
		} else {
			out["error"] = gin.H{"code": "video_expired", "message": "Download link expired"}
		}
	case "failed":
		out["error"] = gin.H{"code": t.ErrorCode, "message": "Video generation failed. The authorization hold was released."}
	case "review":
		if t.ErrorCode == "insufficient_settlement_balance" {
			out["error"] = gin.H{"code": t.ErrorCode, "message": "Top up your balance promptly. Settlement retries for 24 hours after completion. Do not resubmit."}
		} else {
			out["error"] = gin.H{"code": "review_required", "message": "Settlement pending. Contact support with this task ID. Do not resubmit."}
		}
		out["hold_balance"] = t.HoldBalance
		out["hold_usd"] = t.HoldBalance
	default:
		if t.Status == "submitting" {
			out["status"] = "queued"
		}
		out["hold_balance"] = t.HoldBalance
		out["hold_usd"] = t.HoldBalance
		c.Header("Retry-After", "10")
	}
	c.JSON(http.StatusOK, out)
}
