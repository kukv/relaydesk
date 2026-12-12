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
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// webhookRoute は GitHub の Webhook を受ける経路。:app は App の登録 ID。認証の外に置き、その App の secret の署名で
// 確かめる。
const webhookRoute = "/webhooks/github/:app"

// webhookMaxBytes は GitHub が配信する本文の上限(25 MiB)。
const webhookMaxBytes = 25 << 20

const signaturePrefix = "sha256="

// DeliveryStore は受信した配信を受信の箱に書く(appgithub.Repository が満たす)。
type DeliveryStore interface {
	InsertDelivery(ctx context.Context, d appgithub.Delivery) (bool, error)
}

// WebhookKeys は App の登録の Webhook の secret とワークスペースを返す(appgithub.Service が満たす)。登録が無ければ
// ErrNotFound。
type WebhookKeys interface {
	WebhookKey(ctx context.Context, id github.AppRegistrationID) (secret []byte, ws workspace.ID, err error)
}

// NewGitHubWebhook は GitHub の Webhook を App ごとに受けるハンドラを返す。生の本文の X-Hub-Signature-256 を、経路の
// 登録の secret で確かめ、取り込むイベントだけを配信の表に書いて 202 を返す(すでにある配信 ID でも 202)。それ以外の
// イベントは 204。登録が UUID でない・無い・署名が合わないは、どれも同じ 401 にする(登録の有無を見分けさせない)。
// 配信 ID は {登録 ID}:{X-GitHub-Delivery}(同じ配信を別の App が受けても別の行にする)。
func NewGitHubWebhook(keys WebhookKeys, store DeliveryStore, now func() time.Time) gin.HandlerFunc {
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
		ctx := c.Request.Context()
		reg, err := github.ParseAppRegistrationID(c.Param("app"))
		if err != nil {
			rejectSignature(c)
			return
		}
		key, ws, err := keys.WebhookKey(ctx, reg)
		if errors.Is(err, domain.ErrNotFound) {
			rejectSignature(c)
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "read github webhook key", "error", err, "registration", reg.String())
			c.AbortWithStatusJSON(http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: internalMessage})
			return
		}
		if !validSignature(key, body, c.GetHeader("X-Hub-Signature-256")) {
			rejectSignature(c)
			return
		}
		event := c.GetHeader("X-GitHub-Event")
		if !appgithub.IsHandledEvent(event) {
			c.Status(http.StatusNoContent)
			return
		}
		id = reg.String() + ":" + id
		if _, err := store.InsertDelivery(ctx, appgithub.Delivery{
			ID: id, Event: event, Registration: reg, Workspace: ws, Payload: body, ReceivedAt: now(),
		}); err != nil {
			slog.ErrorContext(ctx, "store github delivery", "error", err, "delivery", id)
			c.AbortWithStatusJSON(http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: internalMessage})
			return
		}
		c.Status(http.StatusAccepted)
	}
}

// rejectSignature は署名を確かめられない配信を 401 にする(理由にかかわらず同じ本文)。
func rejectSignature(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, api.Error{Code: api.ErrorCodeUnauthorized, Message: "invalid signature"})
}

// validSignature は header が "sha256=<hex>" で、body の HMAC-SHA256 と一致するかを返す。鍵が空なら、誰でも署名を
// 作れるので一致を見ずに偽を返す。
func validSignature(key, body []byte, header string) bool {
	if len(key) == 0 {
		return false
	}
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
