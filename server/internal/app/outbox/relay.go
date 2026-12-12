package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
)

// relayBatch は 1 回に送信箱から取る件数。
const relayBatch = 100

// Store は送信箱の読み書き。
type Store interface {
	// Unsent は未送信の行を書いた順に limit 件まで返す。
	Unsent(ctx context.Context, limit int) ([]Message, error)
	// MarkSent は ids の行を at に送信済みにする。
	MarkSent(ctx context.Context, ids []occurrence.ID, at time.Time) error
	// PurgeSent は before より前に送信済みにした行を消し、消した行の数を返す。
	PurgeSent(ctx context.Context, before time.Time) (int64, error)
}

// Sender は出来事を JetStream へ送る。id は重複除去のメッセージ ID になる。
type Sender interface {
	Publish(ctx context.Context, id uuid.UUID, payload []byte) error
}

// Relay は送信箱の未送信の行を JetStream へ中継する。
type Relay struct {
	store  Store
	sender Sender
	now    func() time.Time
}

func NewRelay(store Store, sender Sender, now func() time.Time) *Relay {
	return &Relay{store: store, sender: sender, now: now}
}

// Flush は未送信の行を書いた順に、無くなるまで送り、送った件数を返す。
// 1 件でも送れなければそこで止め、送れた分だけ送信済みにする(順を崩さない)。
// 送れた分の MarkSent は ctx の取消に左右されない(停止の最中でも、送った行を送信済みに残す)。
// 送った後に送信済みにする前に落ちても、同じ ID の再送は JetStream が重複として落とす。
func (r *Relay) Flush(ctx context.Context) (int, error) {
	total := 0
	for {
		msgs, err := r.store.Unsent(ctx, relayBatch)
		if err != nil {
			return total, fmt.Errorf("list unsent: %w", err)
		}
		if len(msgs) == 0 {
			return total, nil
		}
		ids := make([]occurrence.ID, 0, len(msgs))
		var sendErr error
		for _, m := range msgs {
			if sendErr = r.sender.Publish(ctx, uuid.UUID(m.ID), m.Payload); sendErr != nil {
				break
			}
			ids = append(ids, m.ID)
		}
		if len(ids) > 0 {
			if err := r.store.MarkSent(context.WithoutCancel(ctx), ids, r.now()); err != nil {
				return total, fmt.Errorf("mark sent: %w", err)
			}
			total += len(ids)
		}
		if sendErr != nil {
			return total, fmt.Errorf("publish: %w", sendErr)
		}
	}
}
