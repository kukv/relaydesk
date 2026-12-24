package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// eventsRoute はワークスペースのイベントを SSE で流す経路(gin のパターン)。
// 生成ルートと同じ :workspaceId を使う(名前が違うと gin が panic する)。
const eventsRoute = "/api/workspaces/:workspaceId/events"

// EventStreamer は SSE の購読を開き、イベントを接続ごとに振り分ける(realtime.Service が満たす)。
type EventStreamer interface {
	Open(ctx context.Context, actor user.ID, ws workspace.ID) (*realtime.Subscription, error)
	Decide(ctx context.Context, actor user.ID, e app.Event) (realtime.Decision, error)
}

// NewEventsHandler はワークスペースのイベントを SSE で流すハンドラを返す。
// strict モードの生成ハンドラは 1 イベントごとに flush できないので、gin の生ルートで書く。
// 接続を保つため ping ごとにコメント行を送り、maxLifetime が過ぎたら閉じる(トークンの期限より長く生きないため)。
func NewEventsHandler(rt EventStreamer, ping, maxLifetime time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		// DB を引くので *gin.Context でなくリクエストの context を渡す(detachContext と同じ理由)。
		ctx := c.Request.Context()
		actor, err := RequireRegistered(ctx)
		if err != nil {
			WriteError(c, err)
			return
		}
		ws, err := workspace.ParseID(c.Param("workspaceId"))
		if err != nil {
			WriteError(c, err)
			return
		}
		sub, err := rt.Open(ctx, actor.ID, ws)
		if err != nil {
			// 購読の上限は domain のエラーではなく、openapi の ErrorCode にも無い(コードを足すと契約の破壊的変更になる)ので、
			// MCP の 429 と同じく、本文はテキストで断る。
			if errors.Is(err, realtime.ErrTooManySubscriptions) {
				c.Header("Retry-After", "5")
				c.String(http.StatusTooManyRequests, "too many subscriptions")
				c.Abort()
				return
			}
			WriteError(c, err)
			return
		}
		defer sub.Close()

		h := c.Writer.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		// リバースプロキシのバッファリングを止める。
		h.Set("X-Accel-Buffering", "no")
		c.Status(http.StatusOK)
		c.Writer.WriteHeaderNow()
		c.Writer.Flush()

		// handle はイベントを 1 つ振り分けて、書くものは書く。接続を続けるなら true。
		handle := func(e app.Event) bool {
			d, err := rt.Decide(ctx, actor.ID, e)
			if err != nil {
				// 切断で DB 呼び出しが止まっただけなら記録しない。
				if ctx.Err() == nil {
					slog.ErrorContext(ctx, "decide event delivery", "error", err, "path", c.Request.URL.Path)
				}
				return false
			}
			if d.Writes() {
				if err := writeEvent(c, e); err != nil {
					return false
				}
			}
			return !d.Closes()
		}

		ticker := time.NewTicker(ping)
		defer ticker.Stop()
		lifetime := time.NewTimer(maxLifetime)
		defer lifetime.Stop()
		for {
			select {
			case e := <-sub.Events():
				if !handle(e) {
					return
				}
			case <-sub.Done():
				// MembershipRevoked は届けると同時に Done が閉じるので、残りを振り分けてから終わる。
				for {
					select {
					case e := <-sub.Events():
						if !handle(e) {
							return
						}
					default:
						return
					}
				}
			case <-ticker.C:
				if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
					return
				}
				c.Writer.Flush()
			case <-lifetime.C:
				return
			case <-ctx.Done():
				return
			}
		}
	}
}

// writeEvent はイベントを 1 フレーム書いて flush する。
func writeEvent(c *gin.Context, e app.Event) error {
	name, data, err := eventFrame(e)
	if err != nil {
		// 変換の登録漏れ。ストリームを閉じるので、気づけるようにログを残す。
		slog.ErrorContext(c.Request.Context(), "unknown event", "error", err, "path", c.Request.URL.Path)
		return err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", name, b); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

// eventFrame はイベントの名前と data を返す。
// EmptyEventData は map なので、nil(null になる)ではなく空の値を渡して {} にする。
func eventFrame(e app.Event) (string, any, error) {
	// 種類を足すときは infra/eventbus/codec.go と realtime.Service.Decide にも足す。
	switch e := e.(type) {
	case app.TaskChanged:
		return "task.changed", api.TaskEventData{TaskId: uuid.UUID(e.TaskID), ProjectId: uuid.UUID(e.ProjectID)}, nil
	case app.TaskRemoved:
		return "task.removed", api.TaskEventData{TaskId: uuid.UUID(e.TaskID), ProjectId: uuid.UUID(e.ProjectID)}, nil
	case app.ProjectChanged:
		return "project.changed", api.ProjectEventData{ProjectId: uuid.UUID(e.ProjectID)}, nil
	case app.CommentChanged:
		return "comment.changed", api.CommentEventData{TaskId: uuid.UUID(e.TaskID), ProjectId: uuid.UUID(e.ProjectID), CommentId: uuid.UUID(e.CommentID)}, nil
	case app.AgentRunChanged:
		return "agent_run.changed", api.AgentRunEventData{ProjectId: uuid.UUID(e.ProjectID), TaskId: uuid.UUID(e.TaskID), RunId: uuid.UUID(e.RunID)}, nil
	case app.MembershipRevoked:
		return "membership.revoked", api.EmptyEventData{}, nil
	case app.NotificationChanged:
		return "notification.changed", api.EmptyEventData{}, nil
	}
	return "", nil, fmt.Errorf("unknown event %T", e)
}
