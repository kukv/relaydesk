package realtime_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func wsID() workspace.ID { return workspace.ID(uuid.New()) }
func who() principal.Principal {
	return principal.Principal{Kind: principal.KindUser, ID: uuid.New()}
}

func closed(s *realtime.Subscription) bool {
	select {
	case <-s.Done():
		return true
	default:
		return false
	}
}

func TestBroker_DeliversToSameWorkspaceOnly(t *testing.T) {
	b := realtime.NewBroker()
	a, other := wsID(), wsID()
	sa := subscribe(t, b, a, who())
	sb := subscribe(t, b, other, who())

	b.Publish(app.ProjectChanged{WorkspaceID: a})

	select {
	case e := <-sa.Events():
		if e.Workspace() != a {
			t.Fatalf("ワークスペースが違う: %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("A が受け取れない")
	}
	select {
	case e := <-sb.Events():
		t.Fatalf("B が受け取ってしまった: %v", e)
	default:
	}
}

func TestBroker_RevokedClosesOnlyTarget(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	p1, p2 := who(), who()
	s1 := subscribe(t, b, a, p1)
	s2 := subscribe(t, b, a, p2)

	b.Publish(app.MembershipRevoked{WorkspaceID: a, Principal: p1})

	select {
	case <-s1.Events():
	case <-time.After(time.Second):
		t.Fatal("p1 が受け取れない")
	}
	if !closed(s1) {
		t.Fatal("p1 の購読が閉じていない")
	}
	select {
	case e := <-s2.Events():
		t.Fatalf("p2 が受け取ってしまった: %v", e)
	default:
	}
	if closed(s2) {
		t.Fatal("p2 の購読が閉じている")
	}

	b.Publish(app.ProjectChanged{WorkspaceID: a})
	select {
	case <-s2.Events():
	case <-time.After(time.Second):
		t.Fatal("p2 が ProjectChanged を受け取れない")
	}
}

// 子の多いタスクの移動は一度に多くのイベントを出すので、バッファは 64 件まで溜められる。65 件目であふれる。
func TestBroker_FullBufferClosesSubscription(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	s := subscribe(t, b, a, who())

	for range 64 {
		b.Publish(app.ProjectChanged{WorkspaceID: a})
	}
	if closed(s) {
		t.Fatal("64 件で購読が閉じた")
	}

	finished := make(chan struct{})
	go func() {
		b.Publish(app.ProjectChanged{WorkspaceID: a})
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("publish がブロックした")
	}
	if !closed(s) {
		t.Fatal("バッファあふれで購読が閉じていない")
	}
}

func TestBroker_ShutdownClosesAll(t *testing.T) {
	b := realtime.NewBroker()
	s1 := subscribe(t, b, wsID(), who())
	s2 := subscribe(t, b, wsID(), who())

	b.Shutdown()

	if !closed(s1) || !closed(s2) {
		t.Fatal("Shutdown で閉じていない")
	}
	if !closed(subscribe(t, b, wsID(), who())) {
		t.Fatal("Shutdown 後の Subscribe が閉じていない")
	}
}

func TestBroker_CloseUnsubscribes(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	s := subscribe(t, b, a, who())

	s.Close()
	b.Publish(app.ProjectChanged{WorkspaceID: a})
	s.Close()

	if !closed(s) {
		t.Fatal("Close 後に Done が閉じていない")
	}
	select {
	case e := <-s.Events():
		t.Fatalf("Close 後に届いた: %v", e)
	default:
	}
}

func TestBroker_DisconnectAllKeepsAccepting(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	before := subscribe(t, b, a, who())

	b.DisconnectAll()

	if !closed(before) {
		t.Fatal("既存の購読が閉じていない")
	}
	after := subscribe(t, b, a, who())
	if closed(after) {
		t.Fatal("DisconnectAll の後の購読が閉じている")
	}
	b.Publish(app.ProjectChanged{WorkspaceID: a})
	select {
	case <-after.Events():
	case <-time.After(time.Second):
		t.Fatal("DisconnectAll の後の購読に届かない")
	}
}

// 通知の変更は宛先の本人の購読にだけ届け、届けても閉じない。
func TestBroker_NotificationOnlyToRecipient(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	me, other := user.NewID(), user.NewID()
	s1 := subscribe(t, b, a, me.Principal())
	s2 := subscribe(t, b, a, other.Principal())

	b.Publish(app.NotificationChanged{WorkspaceID: a, Recipient: me})

	select {
	case <-s1.Events():
	case <-time.After(time.Second):
		t.Fatal("宛先が受け取れない")
	}
	if closed(s1) {
		t.Fatal("宛先の購読が閉じている")
	}
	select {
	case e := <-s2.Events():
		t.Fatalf("宛先でない人が受け取ってしまった: %v", e)
	default:
	}
}

func subscribe(t *testing.T, b *realtime.Broker, ws workspace.ID, who principal.Principal) *realtime.Subscription {
	t.Helper()
	s, err := b.Subscribe(ws, who)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	return s
}

func tooMany(t *testing.T, b *realtime.Broker, ws workspace.ID, who principal.Principal) {
	t.Helper()
	s, err := b.Subscribe(ws, who)
	if !errors.Is(err, realtime.ErrTooManySubscriptions) {
		t.Fatalf("Subscribe err = %v, want ErrTooManySubscriptions", err)
	}
	if s != nil {
		t.Fatal("上限を超えた購読が返った")
	}
}

// 1 人の購読が上限に達したら断る。ほかの人は影響を受けず、閉じれば空く(閉じ方は Close・あふれ・取り消し・全切断のどれでも)。
func TestBroker_LimitsSubscriptionsPerPrincipal(t *testing.T) {
	b := realtime.NewBroker(realtime.WithLimits(2, 100))
	a := wsID()
	me, other := who(), who()
	s1 := subscribe(t, b, a, me)
	s2 := subscribe(t, b, a, me)

	tooMany(t, b, a, me)
	// 別のワークスペースへの購読も、同じ人の分として数える。
	tooMany(t, b, wsID(), me)
	subscribe(t, b, a, other)

	s1.Close()
	s1.Close() // 2 回閉じても 2 本分は空かない
	s3 := subscribe(t, b, a, me)
	tooMany(t, b, a, me)

	// バッファあふれで閉じた分も空く。
	for range 65 {
		b.Publish(app.ProjectChanged{WorkspaceID: a})
	}
	if !closed(s2) || !closed(s3) {
		t.Fatal("あふれた購読が閉じていない")
	}
	subscribe(t, b, a, me)
	subscribe(t, b, a, me)
	tooMany(t, b, a, me)
}

func TestBroker_RevokedFreesSlot(t *testing.T) {
	b := realtime.NewBroker(realtime.WithLimits(1, 100))
	a := wsID()
	me := who()
	subscribe(t, b, a, me)
	tooMany(t, b, a, me)

	b.Publish(app.MembershipRevoked{WorkspaceID: a, Principal: me})
	subscribe(t, b, a, me)
}

// プロセス全体の上限に達したら、だれからの購読も断る。空けば受け付ける。
func TestBroker_LimitsTotalSubscriptions(t *testing.T) {
	b := realtime.NewBroker(realtime.WithLimits(10, 3))
	a := wsID()
	s1 := subscribe(t, b, a, who())
	subscribe(t, b, a, who())
	subscribe(t, b, wsID(), who())

	tooMany(t, b, a, who())
	tooMany(t, b, wsID(), who())

	s1.Close()
	subscribe(t, b, a, who())
	tooMany(t, b, a, who())
}

// DisconnectAll で切れた購読は数から外れ、あとで Close しても、新しい購読の数を巻き込まない。
func TestBroker_DisconnectAllResetsCounts(t *testing.T) {
	b := realtime.NewBroker(realtime.WithLimits(1, 100))
	a := wsID()
	me := who()
	old := subscribe(t, b, a, me)

	b.DisconnectAll()
	fresh := subscribe(t, b, a, me)
	old.Close() // 切れた古い購読を閉じても、fresh の分は空かない
	tooMany(t, b, a, me)

	fresh.Close()
	subscribe(t, b, a, me)
}

// Shutdown の後の購読は閉じた状態で返り、数えない。
func TestBroker_ShutdownSubscriptionIsNotCounted(t *testing.T) {
	b := realtime.NewBroker(realtime.WithLimits(1, 1))
	b.Shutdown()
	for range 3 {
		if !closed(subscribe(t, b, wsID(), who())) {
			t.Fatal("Shutdown の後の購読が開いている")
		}
	}
}
