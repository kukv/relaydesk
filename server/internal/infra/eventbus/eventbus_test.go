package eventbus_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

// compose.yml と同じ NATS イメージ。
const natsImage = "nats:2.15.3-alpine@sha256:558394a23dd3c36f2d3a64b51865fd09908010e80a542cea5e75c2af543ed62a"

var (
	once    sync.Once
	url     string
	initErr error
)

// serverURL はテストバイナリで共有する NATS の URL を返す。コンテナは最初の呼び出しで 1 度だけ起動する。
func serverURL(t *testing.T) string {
	t.Helper()
	once.Do(func() {
		ctx := context.Background()
		ctr, err := tcnats.Run(ctx, natsImage)
		if err != nil {
			initErr = fmt.Errorf("start nats container: %w", err)
			return
		}
		url, initErr = ctr.ConnectionString(ctx)
	})
	if initErr != nil {
		t.Fatalf("eventbus: %v", initErr)
	}
	return url
}

func open(t *testing.T) eventbus.Conn {
	t.Helper()
	c, err := eventbus.Open(serverURL(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestOpen_UnsupportedScheme(t *testing.T) {
	if _, err := eventbus.Open("kafka://localhost:9092"); err == nil {
		t.Fatal("未対応のスキームでエラーにならない")
	}
}

func TestNATS_PublishSubscribe(t *testing.T) {
	a, b := open(t), open(t)
	topic := "test." + uuid.NewString()
	got := make(chan []byte, 1)
	unsubscribe, err := a.Subscribe(topic, func(p []byte) { got <- p }, func() {})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = unsubscribe() })

	if err := b.Publish(topic, []byte("hello")); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case p := <-got:
		if string(p) != "hello" {
			t.Fatalf("payload = %q", p)
		}
	case <-time.After(time.Second):
		t.Fatal("別の接続から送ったメッセージが届かない")
	}
}

// replica は 1 台分の Broker と Relay。
func replica(t *testing.T) (*realtime.Broker, *eventbus.Relay) {
	t.Helper()
	c := open(t)
	b := realtime.NewBroker()
	r := eventbus.NewRelay(c, b)
	if err := r.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = r.Stop() })
	return b, r
}

// 別の台で出したイベントが、この台の購読に届く。
func TestNATS_CrossReplicaDelivery(t *testing.T) {
	brokerA, _ := replica(t)
	_, relayB := replica(t)
	ws := wsID()
	p1, p2 := who(), who()
	s1 := subscribe(t, brokerA, ws, p1)
	s2 := subscribe(t, brokerA, ws, p2)

	relayB.Publish(context.Background(), app.MembershipRevoked{WorkspaceID: ws, Principal: p1})

	select {
	case <-s1.Events():
	case <-time.After(2 * time.Second):
		t.Fatal("p1 に MembershipRevoked が届かない")
	}
	select {
	case <-s1.Done():
	case <-time.After(time.Second):
		t.Fatal("p1 の購読が閉じない")
	}

	relayB.Publish(context.Background(), app.ProjectChanged{WorkspaceID: ws})
	select {
	case e := <-s2.Events():
		if _, ok := e.(app.ProjectChanged); !ok {
			t.Fatalf("p2 に ProjectChanged より先に %#v が届いた", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("p2 に ProjectChanged が届かない")
	}
}
