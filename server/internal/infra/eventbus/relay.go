package eventbus

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
)

// Topic はイベントを運ぶ subject。ワークスペース ID はメッセージの中に入れる。
const Topic = "relaydesk.events"

// Relay は app.Publisher の実装。イベントをメッセージ基盤へ送り、
// 基盤から届いたイベント(この台が送った分も含む)を手元の Broker へ配る。
type Relay struct {
	bus   Conn
	local *realtime.Broker

	mu          sync.Mutex
	unsubscribe func() error
}

var _ app.Publisher = (*Relay)(nil)

func NewRelay(bus Conn, local *realtime.Broker) *Relay {
	return &Relay{bus: bus, local: local}
}

// Publish はコミットの後にイベントを基盤へ送る(トランザクションの外ならすぐ送る)。
// 手元の購読へは直接配らない(基盤経由で 1 回だけ届く)。失敗はログに残すだけで、呼び出し元には返さない。
func (r *Relay) Publish(ctx context.Context, e app.Event) {
	app.AfterCommit(ctx, func() {
		b, err := encode(e)
		if err != nil {
			slog.Error("encode event", "error", err)
			return
		}
		if err := r.bus.Publish(Topic, b); err != nil {
			slog.Error("publish event", "error", err)
		}
	})
}

// Start は基盤の購読を始める。基盤が切れた・つなぎ直したときは、取りこぼしに備えて手元の購読を全部閉じる。
func (r *Relay) Start() error {
	unsubscribe, err := r.bus.Subscribe(Topic, r.receive, r.local.DisconnectAll)
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", Topic, err)
	}
	r.mu.Lock()
	r.unsubscribe = unsubscribe
	r.mu.Unlock()
	return nil
}

// Stop は基盤の購読をやめる。Start の前なら何もしない。
func (r *Relay) Stop() error {
	r.mu.Lock()
	unsubscribe := r.unsubscribe
	r.unsubscribe = nil
	r.mu.Unlock()
	if unsubscribe == nil {
		return nil
	}
	return unsubscribe()
}

// receive は基盤から届いたメッセージを手元の購読へ配る。壊れたものはログに残して捨てる。
func (r *Relay) receive(payload []byte) {
	e, err := decode(payload)
	if err != nil {
		slog.Warn("drop event", "error", err)
		return
	}
	r.local.Publish(e)
}
