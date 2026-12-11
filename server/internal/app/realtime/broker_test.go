package realtime_test

import (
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
	sa := b.Subscribe(a, who())
	sb := b.Subscribe(other, who())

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
	s1 := b.Subscribe(a, p1)
	s2 := b.Subscribe(a, p2)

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
	s := b.Subscribe(a, who())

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
	s1 := b.Subscribe(wsID(), who())
	s2 := b.Subscribe(wsID(), who())

	b.Shutdown()

	if !closed(s1) || !closed(s2) {
		t.Fatal("Shutdown で閉じていない")
	}
	if !closed(b.Subscribe(wsID(), who())) {
		t.Fatal("Shutdown 後の Subscribe が閉じていない")
	}
}

func TestBroker_CloseUnsubscribes(t *testing.T) {
	b := realtime.NewBroker()
	a := wsID()
	s := b.Subscribe(a, who())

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
	before := b.Subscribe(a, who())

	b.DisconnectAll()

	if !closed(before) {
		t.Fatal("既存の購読が閉じていない")
	}
	after := b.Subscribe(a, who())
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
	s1 := b.Subscribe(a, me.Principal())
	s2 := b.Subscribe(a, other.Principal())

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
