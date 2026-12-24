package eventbus_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

// fakeBus はメモリ上のメッセージ基盤。Publish は購読があれば同じ goroutine で届ける。
type fakeBus struct {
	mu          sync.Mutex
	published   [][]byte
	onMessage   func([]byte)
	onInterrupt func()
	publishErr  error
}

func (f *fakeBus) Publish(_ string, payload []byte) error {
	f.mu.Lock()
	f.published = append(f.published, payload)
	on, err := f.onMessage, f.publishErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if on != nil {
		on(payload)
	}
	return nil
}

func (f *fakeBus) Subscribe(_ string, onMessage func([]byte), onInterrupt func()) (func() error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onMessage, f.onInterrupt = onMessage, onInterrupt
	return func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.onMessage, f.onInterrupt = nil, nil
		return nil
	}, nil
}

func (f *fakeBus) Close() error { return nil }

func (f *fakeBus) deliverRaw(b []byte) {
	f.mu.Lock()
	on := f.onMessage
	f.mu.Unlock()
	on(b)
}

func (f *fakeBus) interrupt() {
	f.mu.Lock()
	on := f.onInterrupt
	f.mu.Unlock()
	on()
}

func (f *fakeBus) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.published)
}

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

func received(t *testing.T, s *realtime.Subscription) app.Event {
	t.Helper()
	select {
	case e := <-s.Events():
		return e
	case <-time.After(time.Second):
		t.Fatal("イベントが届かない")
		return nil
	}
}

func nothing(t *testing.T, s *realtime.Subscription) {
	t.Helper()
	select {
	case e := <-s.Events():
		t.Fatalf("届いてはいけないイベントが届いた: %v", e)
	default:
	}
}

func startedRelay(t *testing.T) (*fakeBus, *realtime.Broker, *eventbus.Relay) {
	t.Helper()
	bus := &fakeBus{}
	b := realtime.NewBroker()
	r := eventbus.NewRelay(bus, b)
	if err := r.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = r.Stop() })
	return bus, b, r
}

func TestRelay_PublishOutsideTxSendsImmediately(t *testing.T) {
	bus, b, r := startedRelay(t)
	a := wsID()
	s := subscribe(t, b, a, who())

	want := app.ProjectChanged{WorkspaceID: a}
	r.Publish(context.Background(), want)

	if bus.count() != 1 {
		t.Fatalf("基盤へ送られた数 = %d, want 1", bus.count())
	}
	if got := received(t, s); got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

// トランザクションの中で出したイベントは、コミットするまで送らない。ロールバックした変更を画面に取り直させないため。
func TestRelay_PublishInTxWaitsForCommit(t *testing.T) {
	bus, b, r := startedRelay(t)
	a := wsID()
	s := subscribe(t, b, a, who())
	ctx, runAfterCommit := app.WithAfterCommit(context.Background())

	r.Publish(ctx, app.ProjectChanged{WorkspaceID: a})

	if bus.count() != 0 {
		t.Fatalf("コミット前に基盤へ送られた: %d 件", bus.count())
	}
	nothing(t, s)

	runAfterCommit()

	if bus.count() != 1 {
		t.Fatalf("コミット後に基盤へ送られた数 = %d, want 1", bus.count())
	}
	received(t, s)
}

// 手元の購読へは直接配らず、基盤から戻ってきたものだけを配る(自分の送った分が 2 回届かないため)。
func TestRelay_PublishGoesThroughBusOnly(t *testing.T) {
	bus := &fakeBus{}
	b := realtime.NewBroker()
	r := eventbus.NewRelay(bus, b)
	a := wsID()
	s := subscribe(t, b, a, who())

	r.Publish(context.Background(), app.ProjectChanged{WorkspaceID: a})

	nothing(t, s)
	if bus.count() != 1 {
		t.Fatalf("基盤へ送られた数 = %d, want 1", bus.count())
	}
}

func TestRelay_IgnoresBrokenMessage(t *testing.T) {
	bus, b, r := startedRelay(t)
	a := wsID()
	s := subscribe(t, b, a, who())

	bus.deliverRaw([]byte("{"))
	if closed(s) {
		t.Fatal("壊れたメッセージで購読が閉じた")
	}
	nothing(t, s)
	r.Publish(context.Background(), app.ProjectChanged{WorkspaceID: a})
	received(t, s)
}

func TestRelay_InterruptClosesLocalSubscriptions(t *testing.T) {
	bus, b, r := startedRelay(t)
	a := wsID()
	before := subscribe(t, b, a, who())

	bus.interrupt()

	if !closed(before) {
		t.Fatal("基盤の断で既存の購読が閉じていない")
	}
	after := subscribe(t, b, a, who())
	r.Publish(context.Background(), app.ProjectChanged{WorkspaceID: a})
	received(t, after)
}

func TestRelay_PublishErrorDoesNotPanic(t *testing.T) {
	bus, b, r := startedRelay(t)
	bus.mu.Lock()
	bus.publishErr = errors.New("down")
	bus.mu.Unlock()
	a := wsID()
	s := subscribe(t, b, a, who())

	r.Publish(context.Background(), app.ProjectChanged{WorkspaceID: a})

	nothing(t, s)
}

func subscribe(t *testing.T, b *realtime.Broker, ws workspace.ID, who principal.Principal) *realtime.Subscription {
	t.Helper()
	s, err := b.Subscribe(ws, who)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	return s
}
