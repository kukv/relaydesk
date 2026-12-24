// Package inflight は、同時に処理する要求の数の上限。
package inflight

import (
	"sync"

	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Limiter は処理中の要求の数を、プロセス全体と利用者ごとに数える。待たせず、上限を超える要求はすぐ断る。
type Limiter struct {
	mu      sync.Mutex
	total   int
	perUser map[user.ID]int

	maxTotal, maxPerUser int
}

// NewLimiter はプロセス全体で maxTotal 本、利用者 1 人あたり maxPerUser 本までの Limiter を返す。
func NewLimiter(maxTotal, maxPerUser int) *Limiter {
	return &Limiter{perUser: map[user.ID]int{}, maxTotal: maxTotal, maxPerUser: maxPerUser}
}

// Acquire は枠を取れたら true を返す。取れたら、処理が終わったときに Release を呼ぶ。
func (l *Limiter) Acquire(id user.ID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maxTotal || l.perUser[id] >= l.maxPerUser {
		return false
	}
	l.total++
	l.perUser[id]++
	return true
}

// Release は Acquire で取った枠を戻す。
func (l *Limiter) Release(id user.ID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.perUser[id]--; l.perUser[id] <= 0 {
		delete(l.perUser, id)
	}
}
