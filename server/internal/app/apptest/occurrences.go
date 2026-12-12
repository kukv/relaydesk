package apptest

import (
	"context"
	"slices"
	"sync"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
)

// Occurrences は app.OccurrenceRecorder のフェイク。本物の送信箱はトランザクションの中で書き、ロールバックすれば
// 残らないので、app.AfterCommit に登録して記録する(ロールバックした試行の出来事は記録されない)。
type Occurrences struct {
	mu   sync.Mutex
	list []occurrence.Occurrence
}

func (r *Occurrences) Record(ctx context.Context, o occurrence.Occurrence) error {
	app.AfterCommit(ctx, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.list = append(r.list, o)
	})
	return nil
}

// All は記録した出来事を記録した順に返す。
func (r *Occurrences) All() []occurrence.Occurrence {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.list)
}
