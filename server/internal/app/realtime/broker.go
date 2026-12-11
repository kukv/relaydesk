// Package realtime はワークスペースごとのプロセス内の pub/sub(SSE の接続へイベントを配る)を提供する。
package realtime

import (
	"sync"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// bufferSize は購読ごとの未読イベントの上限。超えたら購読を閉じる。
// 子の多いタスクの移動は一度に多くのイベントを出すため、多めに取る。
const bufferSize = 64

// Broker はワークスペース ID ごとに購読を管理し、イベントを配る。
type Broker struct {
	mu     sync.Mutex
	subs   map[workspace.ID]map[*Subscription]struct{}
	closed bool
}

func NewBroker() *Broker {
	return &Broker{subs: map[workspace.ID]map[*Subscription]struct{}{}}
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
		delete(set, s)
		if len(set) == 0 {
			delete(b.subs, s.workspace)
		}
	}
	s.once.Do(func() { close(s.done) })
}

// Subscribe はワークスペース ws の購読を始める。Shutdown の後は閉じた購読を返す。
func (b *Broker) Subscribe(ws workspace.ID, who principal.Principal) *Subscription {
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
		return s
	}
	set, ok := b.subs[ws]
	if !ok {
		set = map[*Subscription]struct{}{}
		b.subs[ws] = set
	}
	set[s] = struct{}{}
	return s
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
}
