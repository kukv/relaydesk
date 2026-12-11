// Package apptest は app のユースケースのテストで使うフェイクを提供する。
package apptest

import (
	"context"
	"slices"
	"sync"

	"github.com/kukv/relaydesk/server/internal/app"
)

// Recorder は app.Publisher のフェイク。本物と同じく app.AfterCommit に登録して記録するので、
// ロールバックした試行で出したイベントは記録されない。
type Recorder struct {
	mu     sync.Mutex
	events []app.Event
}

func (r *Recorder) Publish(ctx context.Context, e app.Event) {
	app.AfterCommit(ctx, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.events = append(r.events, e)
	})
}

// Events は記録したイベントを出した順に返す。
func (r *Recorder) Events() []app.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}
