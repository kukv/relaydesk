package eventbus_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"

	"github.com/kukv/relaydesk/server/internal/app/outbox"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

const streamName = "RELAYDESK_OCCURRENCES"

var (
	jsOnce    sync.Once
	jsURL     string
	jsInitErr error
)

// jetStreamURL は JetStream 有効の NATS の URL を返す。コンテナは最初の呼び出しで 1 度だけ起動する。
func jetStreamURL(t *testing.T) string {
	t.Helper()
	jsOnce.Do(func() {
		ctx := context.Background()
		ctr, err := tcnats.Run(ctx, natsImage, testcontainers.WithCmd("-DV", "-js"))
		if err != nil {
			jsInitErr = fmt.Errorf("start nats container: %w", err)
			return
		}
		jsURL, jsInitErr = ctr.ConnectionString(ctx)
	})
	if jsInitErr != nil {
		t.Fatalf("eventbus: %v", jsInitErr)
	}
	return jsURL
}

// resetStream は stream を消して、テスト同士が設定や残りの出来事で影響し合わないようにする。
func resetStream(ctx context.Context, t *testing.T, rawURL string) {
	t.Helper()
	nc, err := nats.Connect(rawURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	if err := js.DeleteStream(ctx, streamName); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatalf("DeleteStream: %v", err)
	}
}

func openStream(t *testing.T, opts ...eventbus.OccurrenceOption) *eventbus.OccurrenceStream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rawURL := jetStreamURL(t)
	resetStream(ctx, t, rawURL)
	s, err := eventbus.OpenOccurrenceStream(ctx, rawURL, opts...)
	if err != nil {
		t.Fatalf("OpenOccurrenceStream: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// streamMessages は stream に残っている件数を返す。
func streamMessages(ctx context.Context, t *testing.T) uint64 {
	t.Helper()
	nc, err := nats.Connect(jetStreamURL(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	st, err := js.Stream(ctx, streamName)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	info, err := st.Info(ctx)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	return info.State.Msgs
}

// waitStreamEmpty は stream が空になるまで待つ。Ack と Term はサーバーの応答を待たずに送るので、反映は後になる。
func waitStreamEmpty(ctx context.Context, t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		n := streamMessages(ctx, t)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stream に %d 件残っている", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestOccurrenceStream_PublishConsume(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	for i := range 3 {
		if err := s.Publish(ctx, uuid.New(), fmt.Appendf(nil, "p%d", i)); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	got := make(chan string, 3)
	cctx, ccancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- s.Consume(cctx, func(_ context.Context, d eventbus.Delivery) error {
			got <- string(d.Payload)
			return nil
		})
	}()
	for i := range 3 {
		select {
		case p := <-got:
			if want := fmt.Sprintf("p%d", i); p != want {
				t.Fatalf("%d 件目 = %q, want %q", i, p, want)
			}
		case <-ctx.Done():
			t.Fatalf("%d 件目が届かない", i)
		}
	}
	ccancel()
	if err := <-done; err != nil {
		t.Fatalf("Consume: %v", err)
	}

	// Ack の後、WorkQueue なので stream は空になる。
	waitStreamEmpty(ctx, t)
}

func TestOccurrenceStream_DedupByID(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	id := uuid.New()
	for range 2 {
		if err := s.Publish(ctx, id, []byte("same")); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}
	if n := streamMessages(ctx, t); n != 1 {
		t.Fatalf("stream の件数 = %d, want 1", n)
	}
}

// サーバの max_payload を超える出来事は、何度送っても届かないので恒久的に送れない印を付けて返す。
func TestOccurrenceStream_MaxPayloadIsUnsendable(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// nats-server の max_payload の既定は 1MiB。
	err := s.Publish(ctx, uuid.New(), make([]byte, 1<<20+1))
	if !errors.Is(err, outbox.ErrUnsendable) || !errors.Is(err, nats.ErrMaxPayload) {
		t.Fatalf("err = %v; want ErrUnsendable wrapping nats.ErrMaxPayload", err)
	}
}

func TestOccurrenceStream_RetryThenFinal(t *testing.T) {
	const backOff = 200 * time.Millisecond
	s := openStream(t, eventbus.WithBackOff([]time.Duration{backOff, backOff, backOff, backOff}))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := s.Publish(ctx, uuid.New(), []byte("x")); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	type call struct {
		attempt int
		final   bool
		at      time.Time
	}
	var mu sync.Mutex
	var calls []call
	// 落ちたときに切り分けられるよう、呼び出しの履歴を出す。
	defer func() {
		if t.Failed() {
			mu.Lock()
			defer mu.Unlock()
			t.Logf("h の呼び出し: %+v", calls)
		}
	}()
	cctx, ccancel := context.WithCancel(ctx)
	defer ccancel()
	done := make(chan error, 1)
	go func() {
		done <- s.Consume(cctx, func(_ context.Context, d eventbus.Delivery) error {
			mu.Lock()
			calls = append(calls, call{d.Attempt, d.Final, time.Now()})
			mu.Unlock()
			return errors.New("always fail")
		})
	}()

	// 常に失敗する出来事は、最後の配信で Term されて初めて stream から消える(Term しなければ、配信の上限に達しても残り続ける)。
	waitStreamEmpty(ctx, t)
	ccancel()
	if err := <-done; err != nil {
		t.Fatalf("Consume: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 5 {
		t.Fatalf("h の呼び出し = %d 回, want 5: %v", len(calls), calls)
	}
	for i, c := range calls {
		if c.attempt != i+1 || c.final != (i == 4) {
			t.Fatalf("calls[%d] = %+v, want attempt=%d final=%v", i, c, i+1, i == 4)
		}
		// 届け直しは BackOff の分だけ間を空ける(すぐに届け直さない)。時計の誤差の分だけ下限を緩める。
		if i > 0 {
			if gap := c.at.Sub(calls[i-1].at); gap < backOff*9/10 {
				t.Fatalf("calls[%d] と calls[%d] の間隔 = %v, want >= %v", i-1, i, gap, backOff*9/10)
			}
		}
	}
}

func TestOccurrenceStream_SerialAcrossConsumers(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const total = 6
	for i := range total {
		if err := s.Publish(ctx, uuid.New(), fmt.Appendf(nil, "p%d", i)); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	var running, maxRunning atomic.Int32
	var mu sync.Mutex
	var order []string
	allDone := make(chan struct{})
	cctx, ccancel := context.WithCancel(ctx)
	defer ccancel()
	handler := func(_ context.Context, d eventbus.Delivery) error {
		n := running.Add(1)
		for {
			m := maxRunning.Load()
			if n <= m || maxRunning.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		running.Add(-1)
		mu.Lock()
		order = append(order, string(d.Payload))
		if len(order) == total {
			close(allDone)
		}
		mu.Unlock()
		return nil
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.Consume(cctx, handler)
		}()
	}
	select {
	case <-allDone:
	case <-ctx.Done():
		t.Fatal("全件が届かない")
	}
	ccancel()
	wg.Wait()

	if m := maxRunning.Load(); m != 1 {
		t.Fatalf("同時に動いた h の最大数 = %d, want 1", m)
	}
	for i, p := range order {
		if want := fmt.Sprintf("p%d", i); p != want {
			t.Fatalf("order[%d] = %q, want %q (全体 %v)", i, p, want, order)
		}
	}
}

func TestOpenOccurrenceStream_NoJetStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// tcnats.Run は既定で -js を付けるので、WithCmd で -js なしに上書きする。
	ctr, err := tcnats.Run(ctx, natsImage, testcontainers.WithCmd("-DV"))
	if err != nil {
		t.Fatalf("start nats container: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	noJS, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("ConnectionString: %v", err)
	}
	s, err := eventbus.OpenOccurrenceStream(ctx, noJS)
	if err == nil {
		_ = s.Close()
		t.Fatal("JetStream なしでエラーにならない")
	}
	if !strings.Contains(err.Error(), "JetStream") {
		t.Fatalf("エラー文に JetStream がない: %v", err)
	}
}

func TestOccurrenceStream_ConsumeFailsWhenConsumerDeleted(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- s.Consume(ctx, func(context.Context, eventbus.Delivery) error { return nil })
	}()

	nc, err := nats.Connect(jetStreamURL(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	// Consume が出来事を待っている状態で消すために、取り出しの要求がサーバーに届くまで待つ。
	for {
		cons, err := js.Consumer(ctx, streamName, "rule-engine")
		if err != nil {
			t.Fatalf("Consumer: %v", err)
		}
		if cons.CachedInfo().NumWaiting > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("消す前に Consume が返った: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := js.DeleteConsumer(ctx, streamName, "rule-engine"); err != nil {
		t.Fatalf("DeleteConsumer: %v", err)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("consumer を消しても Consume がエラーを返さない")
		}
	case <-ctx.Done():
		t.Fatal("consumer を消しても Consume が返らない")
	}
}

// 取り出しの要求が出ていない間に消えた consumer への pull は、削除の知らせではなく no responders になる。
func TestOccurrenceStream_ConsumeFailsWhenConsumerDeletedBetweenPulls(t *testing.T) {
	s := openStream(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	nc, err := nats.Connect(jetStreamURL(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	if err := js.DeleteConsumer(ctx, streamName, "rule-engine"); err != nil {
		t.Fatalf("DeleteConsumer: %v", err)
	}

	err = s.Consume(ctx, func(context.Context, eventbus.Delivery) error { return nil })
	if !errors.Is(err, jetstream.ErrConsumerNotFound) {
		t.Fatalf("Consume = %v, want ErrConsumerNotFound", err)
	}
}

// レプリカ数は stream の設定に入る。単独の nats-server では 2 以上を作れないので、3 を渡すと開けない。
func TestOccurrenceStream_Replicas(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	openStream(t, eventbus.WithReplicas(1))

	nc, err := nats.Connect(jetStreamURL(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	st, err := js.Stream(ctx, streamName)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if got := st.CachedInfo().Config.Replicas; got != 1 {
		t.Errorf("Replicas = %d, want 1", got)
	}

	resetStream(ctx, t, jetStreamURL(t))
	s, err := eventbus.OpenOccurrenceStream(ctx, jetStreamURL(t), eventbus.WithReplicas(3))
	if err == nil {
		_ = s.Close()
		t.Fatal("単独の nats-server で Replicas 3 の stream が開けた")
	}
}
