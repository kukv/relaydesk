package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// webhookRoute は GitHub の Webhook を受ける経路。認証の外に置き、署名で確かめる。
const webhookRoute = "/webhooks/github"

// webhookMaxBytes は GitHub が配信する本文の上限(25 MiB)。
const webhookMaxBytes = 25 << 20

const signaturePrefix = "sha256="

// DeliveryStore は受信した配信を受信の箱に書く(appgithub.Repository が満たす)。
type DeliveryStore interface {
	InsertDelivery(ctx context.Context, d appgithub.Delivery) (bool, error)
}

// NewGitHubWebhook は GitHub の Webhook を受けるハンドラを返す。生の本文の X-Hub-Signature-256 を確かめ、
// 取り込むイベントだけを配信の表に書いて 202 を返す(すでにある配信 ID でも 202)。それ以外のイベントは 204。
func NewGitHubWebhook(secret string, store DeliveryStore, now func() time.Time) gin.HandlerFunc {
	key := []byte(secret)
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, webhookMaxBytes)
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, api.Error{Code: api.ErrorCodeValidation, Message: "payload too large"})
				return
			}
			c.AbortWithStatusJSON(http.StatusBadRequest, api.Error{Code: api.ErrorCodeValidation, Message: "cannot read body"})
			return
		}
		id := c.GetHeader("X-GitHub-Delivery")
		if id == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, api.Error{Code: api.ErrorCodeValidation, Message: "missing X-GitHub-Delivery"})
			return
		}
		if !validSignature(key, body, c.GetHeader("X-Hub-Signature-256")) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, api.Error{Code: api.ErrorCodeUnauthorized, Message: "invalid signature"})
			return
		}
		event := c.GetHeader("X-GitHub-Event")
		if !appgithub.IsHandledEvent(event) {
			c.Status(http.StatusNoContent)
			return
		}
		if _, err := store.InsertDelivery(c.Request.Context(), appgithub.Delivery{
			ID: id, Event: event, Payload: body, ReceivedAt: now(),
		}); err != nil {
			slog.ErrorContext(c.Request.Context(), "store github delivery", "error", err, "delivery", id)
			c.AbortWithStatusJSON(http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: internalMessage})
			return
		}
		c.Status(http.StatusAccepted)
	}
}

// validSignature は header が "sha256=<hex>" で、body の HMAC-SHA256 と一致するかを返す。
func validSignature(key, body []byte, header string) bool {
	hexSum, ok := strings.CutPrefix(header, signaturePrefix)
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSum)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
