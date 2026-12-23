package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/http/reqcancel"
)

// webhookRoute は GitHub の Webhook を受ける経路。:app は App の登録 ID。認証の外に置き、その App の secret の署名で
// 確かめる。
const webhookRoute = "/webhooks/github/:app"

// webhookMaxBytes は受け取る本文の上限。GitHub は 25 MiB まで送りうるが、取り込むイベントはふつう数十 KB で、
// 多くのリポジトリを持つ組織の installation でも数 MiB に収まる。認証の外の口なので、大きな本文で資源を使わせない。
const webhookMaxBytes = 5 << 20

const signaturePrefix = "sha256="

// webhookReadTimeout は本文を読み終えるまでの期限(テストで縮める)。
var webhookReadTimeout = 30 * time.Second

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
// 配信 ID は {登録 ID}:{X-GitHub-Delivery}(同じ配信を別の App が受けても別の行にする)。本文は、登録と署名のヘッダーの
// 形を確かめてから、webhookMaxBytes まで webhookReadTimeout の期限で読む。
func NewGitHubWebhook(keys WebhookKeys, store DeliveryStore, now func() time.Time) gin.HandlerFunc {
	return func(c *gin.Context) {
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
			reqcancel.LogError(ctx, "read github webhook key", err, "registration", reg.String())
			c.AbortWithStatusJSON(http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: internalMessage})
			return
		}
		signature, ok := parseSignature(c.GetHeader("X-Hub-Signature-256"))
		if !ok {
			rejectSignature(c)
			return
		}
		id := c.GetHeader("X-GitHub-Delivery")
		if id == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, api.Error{Code: api.ErrorCodeValidation, Message: "missing X-GitHub-Delivery"})
			return
		}
		body, ok := readWebhookBody(c)
		if !ok {
			return
		}
		if !validSignature(key, body, signature) {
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
			reqcancel.LogError(ctx, "store github delivery", err, "delivery", id)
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

// readWebhookBody は本文を webhookMaxBytes まで、webhookReadTimeout の期限で読む。読めなければ応答を書いて false。
func readWebhookBody(c *gin.Context) ([]byte, bool) {
	if err := http.NewResponseController(c.Writer).SetReadDeadline(time.Now().Add(webhookReadTimeout)); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		slog.WarnContext(c.Request.Context(), "set github webhook read deadline", "error", err)
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, webhookMaxBytes)
	body, err := io.ReadAll(c.Request.Body)
	if err == nil {
		return body, true
	}
	var tooLarge *http.MaxBytesError
	var netErr net.Error
	switch {
	case errors.As(err, &tooLarge):
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, api.Error{Code: api.ErrorCodeValidation, Message: "payload too large"})
	case errors.As(err, &netErr) && netErr.Timeout():
		c.AbortWithStatusJSON(http.StatusRequestTimeout, api.Error{Code: api.ErrorCodeValidation, Message: "body read timed out"})
	default:
		c.AbortWithStatusJSON(http.StatusBadRequest, api.Error{Code: api.ErrorCodeValidation, Message: "cannot read body"})
	}
	return nil, false
}

// parseSignature は header が "sha256=<64 桁の hex>" なら、その値を返す。
func parseSignature(header string) ([]byte, bool) {
	hexSum, ok := strings.CutPrefix(header, signaturePrefix)
	if !ok || len(hexSum) != 2*sha256.Size {
		return nil, false
	}
	sum, err := hex.DecodeString(hexSum)
	if err != nil {
		return nil, false
	}
	return sum, true
}

// validSignature は body の HMAC-SHA256 が signature と一致するかを返す。鍵が空なら、誰でも署名を作れるので一致を
// 見ずに偽を返す。
func validSignature(key, body, signature []byte) bool {
	if len(key) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	return hmac.Equal(signature, mac.Sum(nil))
}
