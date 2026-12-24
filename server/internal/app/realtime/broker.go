// Package realtime はワークスペースごとのプロセス内の pub/sub(SSE の接続へイベントを配る)を提供する。
package realtime

import (
	"errors"
	"sync"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// bufferSize は購読ごとの未読イベントの上限。超えたら購読を閉じる。
// 子の多いタスクの移動は一度に多くのイベントを出すため、多めに取る。
const bufferSize = 64

const (
	// DefaultMaxPerPrincipal は 1 人(エージェント)が同時に持てる購読の既定の上限。画面のタブを複数開いても足りる数で、
	// 切れたことにサーバがまだ気づいていない古い接続(ping の失敗で気づくまで最長 25 秒)が残る間の再接続の分も見込む。
	DefaultMaxPerPrincipal = 10
	// DefaultMaxTotal は 1 つのプロセスが同時に持てる購読の既定の上限。1 つのイベントは購読ごとに権限を DB で確かめ直す
	// (Service.Decide)ので、購読が多いほど、DB の接続の上限(cmd/relaydesk の serverMaxOpenConns)の前に問い合わせが並ぶ。
	DefaultMaxTotal = 500
)

// ErrTooManySubscriptions は購読の上限(人ごと・プロセス全体)を超えたことを表す。待たせても空くとは限らないので、断る。
var ErrTooManySubscriptions = errors.New("too many subscriptions")

// BrokerOption は NewBroker の設定。
type BrokerOption func(*Broker)

// WithLimits は購読の上限を、1 人あたり perPrincipal 本、プロセス全体で total 本にする。0 以下の値は既定のまま。
func WithLimits(perPrincipal, total int) BrokerOption {
	return func(b *Broker) {
		if perPrincipal > 0 {
			b.maxPerPrincipal = perPrincipal
		}
		if total > 0 {
			b.maxTotal = total
		}
	}
}

// Broker はワークスペース ID ごとに購読を管理し、イベントを配る。購読の数は、人ごととプロセス全体で上限を持つ。
type Broker struct {
	mu     sync.Mutex
	subs   map[workspace.ID]map[*Subscription]struct{}
	closed bool
	// total は今ある購読の数で、perPrincipal はそれを人ごとに数えたもの。subs と同じ mu で守る。
	total           int
	perPrincipal    map[principal.Principal]int
	maxPerPrincipal int
	maxTotal        int
}

func NewBroker(opts ...BrokerOption) *Broker {
	b := &Broker{
		subs:            map[workspace.ID]map[*Subscription]struct{}{},
		perPrincipal:    map[principal.Principal]int{},
		maxPerPrincipal: DefaultMaxPerPrincipal,
		maxTotal:        DefaultMaxTotal,
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// Subscription は 1 つの購読。
type Subscription struct {
	broker    *Broker
	workspace workspace.ID
	who       principal.Principal
	ch        chan app.Event
	done      chan struct{}
	once      sync.Once
}

// Events は受信用チャネルを返す。このチャネルは close されない。閉じたことは Done で伝える。
func (s *Subscription) Events() <-chan app.Event { return s.ch }

// Done は購読が閉じられたら close される。
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Principal は購読している人(エージェント)。
func (s *Subscription) Principal() principal.Principal { return s.who }

// WorkspaceID は購読しているワークスペース。
func (s *Subscription) WorkspaceID() workspace.ID { return s.workspace }

// Close は購読を解除して閉じる。何度呼んでもよい。
func (s *Subscription) Close() {
	s.broker.mu.Lock()
	defer s.broker.mu.Unlock()
	s.broker.removeLocked(s)
}

// removeLocked は mu を持った状態で購読を外して閉じる。
func (b *Broker) removeLocked(s *Subscription) {
	if set, ok := b.subs[s.workspace]; ok {
		if _, ok := set[s]; ok {
			delete(set, s)
			b.total--
			if b.perPrincipal[s.who]--; b.perPrincipal[s.who] <= 0 {
				delete(b.perPrincipal, s.who)
			}
		}
		if len(set) == 0 {
			delete(b.subs, s.workspace)
		}
	}
	s.once.Do(func() { close(s.done) })
}

// Subscribe はワークスペース ws の購読を始める。who の購読がすでに上限か、プロセス全体の購読が上限なら、購読を作らず
// ErrTooManySubscriptions を返す。Shutdown の後は、数えずに閉じた購読を返す。
func (b *Broker) Subscribe(ws workspace.ID, who principal.Principal) (*Subscription, error) {
	s := &Subscription{
		broker:    b,
		workspace: ws,
		who:       who,
		ch:        make(chan app.Event, bufferSize),
		done:      make(chan struct{}),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		s.once.Do(func() { close(s.done) })
		return s, nil
	}
	if b.total >= b.maxTotal || b.perPrincipal[who] >= b.maxPerPrincipal {
		return nil, ErrTooManySubscriptions
	}
	set, ok := b.subs[ws]
	if !ok {
		set = map[*Subscription]struct{}{}
		b.subs[ws] = set
	}
	set[s] = struct{}{}
	b.total++
	b.perPrincipal[who]++
	return s, nil
}

// Publish はイベントのワークスペースの購読へ配る。ブロックしない。
// バッファがあふれた購読は閉じる(画面は再接続して取り直す)。
// MembershipRevoked は該当する人の購読にだけ届け、届けたらその購読を閉じる。NotificationChanged は宛先の人の購読に
// だけ届ける(閉じない)。
func (b *Broker) Publish(e app.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, isRevoked := e.(app.MembershipRevoked)
	to, onlyTo := recipientOf(e)
	for s := range b.subs[e.Workspace()] {
		if onlyTo && s.who != to {
			continue
		}
		select {
		case s.ch <- e:
			if isRevoked {
				b.removeLocked(s)
			}
		default:
			b.removeLocked(s)
		}
	}
}

// recipientOf は特定の人(エージェント)の購読にだけ届けるイベントの宛先を返す。誰にでも届けるイベントなら false。
func recipientOf(e app.Event) (principal.Principal, bool) {
	switch e := e.(type) {
	case app.MembershipRevoked:
		return e.Principal, true
	case app.NotificationChanged:
		return e.Recipient.Principal(), true
	}
	return principal.Principal{}, false
}

// Shutdown は全部の購読を閉じる。以後の Subscribe は閉じた購読を返す。
func (b *Broker) Shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.closeAllLocked()
}

// DisconnectAll は今ある購読を全部閉じる。Shutdown と違い、以後の Subscribe は受け付ける。
// メッセージ基盤が切れてイベントを取りこぼしたかもしれないとき、画面に再接続させて取り直させる。
func (b *Broker) DisconnectAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeAllLocked()
}

// closeAllLocked は mu を持った状態で全部の購読を閉じる。
func (b *Broker) closeAllLocked() {
	for _, set := range b.subs {
		for s := range set {
			s.once.Do(func() { close(s.done) })
		}
	}
	b.subs = map[workspace.ID]map[*Subscription]struct{}{}
	b.total = 0
	b.perPrincipal = map[principal.Principal]int{}
}
