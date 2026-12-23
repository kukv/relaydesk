package eventbus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/kukv/relaydesk/server/internal/app/outbox"
)

const (
	// OccurrenceSubject は出来事を運ぶ subject。
	OccurrenceSubject = "relaydesk.occurrences"
	// OccurrenceMaxDeliver は 1 件の出来事を届け直す回数の上限(最初の 1 回を含む)。
	OccurrenceMaxDeliver = 5

	occurrenceStream   = "RELAYDESK_OCCURRENCES"
	occurrenceConsumer = "rule-engine"
	// 同じ ID の重複を見分ける期間。
	occurrenceDedupWindow = 10 * time.Minute
	// Next を待つ 1 回あたりの上限。ctx の終了を拾う間隔になる。
	occurrenceFetchWait = time.Second
)

// defaultOccurrenceBackOff は失敗した出来事を届け直すまでの待ち時間。AckWait にもなる。
var defaultOccurrenceBackOff = []time.Duration{time.Second, 5 * time.Second, 15 * time.Second, time.Minute}

// OccurrenceStream は送信箱の中継の送り先になる。
var _ outbox.Sender = (*OccurrenceStream)(nil)

// Delivery は stream から届いた出来事 1 件。
type Delivery struct {
	Payload []byte
	// Attempt は何回目の配信か(1 始まり)。
	Attempt int
	// Final は最後の配信(Attempt == OccurrenceMaxDeliver)で true。これ以降は届き直さない。
	Final bool
}

// OccurrenceOption は OpenOccurrenceStream の選択肢。
type OccurrenceOption func(*occurrenceConfig)

type occurrenceConfig struct {
	backOff  []time.Duration
	replicas int
}

// WithReplicas は stream を写す nats-server の数。既定は 1。クラスタでは台数(3 など)にして、1 台の故障で失わないようにする。
func WithReplicas(n int) OccurrenceOption {
	return func(c *occurrenceConfig) { c.replicas = n }
}

// withBackOff はテストで届け直しの待ち時間を短くするために使う。
func withBackOff(d []time.Duration) OccurrenceOption {
	return func(c *occurrenceConfig) { c.backOff = d }
}

// OccurrenceStream は、送信箱から worker のルールエンジンへ出来事を運ぶ JetStream の stream と consumer。
type OccurrenceStream struct {
	nc      *nats.Conn
	js      jetstream.JetStream
	cons    jetstream.Consumer
	backOff []time.Duration
}

// OpenOccurrenceStream は NATS につなぎ、stream と consumer が無ければ作り、あれば設定を合わせる。
func OpenOccurrenceStream(ctx context.Context, rawURL string, opts ...OccurrenceOption) (*OccurrenceStream, error) {
	cfg := occurrenceConfig{backOff: defaultOccurrenceBackOff, replicas: 1}
	for _, o := range opts {
		o(&cfg)
	}

	nc, err := nats.Connect(rawURL,
		nats.Name("relaydesk-occurrences"),
		nats.MaxReconnects(-1),
		nats.DrainTimeout(5*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("connect event bus: %w", err)
	}
	s, err := openOccurrenceStream(ctx, nc, cfg)
	if err != nil {
		nc.Close()
		return nil, err
	}
	return s, nil
}

func openOccurrenceStream(ctx context.Context, nc *nats.Conn, cfg occurrenceConfig) (*OccurrenceStream, error) {
	js, err := jetstream.New(nc)
	if err != nil {
		return nil, fmt.Errorf("create jetstream context: %w", err)
	}
	if _, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       occurrenceStream,
		Subjects:   []string{OccurrenceSubject},
		Retention:  jetstream.WorkQueuePolicy,
		Storage:    jetstream.FileStorage,
		Duplicates: occurrenceDedupWindow,
		Replicas:   cfg.replicas,
	}); err != nil {
		if errors.Is(err, jetstream.ErrJetStreamNotEnabled) || errors.Is(err, nats.ErrNoResponders) {
			return nil, fmt.Errorf("create stream: JetStream が有効か確認してください(nats-server に -js が要ります): %w", err)
		}
		return nil, fmt.Errorf("create stream: %w", err)
	}
	// MaxAckPending=1 で、consumer を使う worker が何台あっても処理中の出来事は常に 1 件になる。
	cons, err := js.CreateOrUpdateConsumer(ctx, occurrenceStream, jetstream.ConsumerConfig{
		Durable:       occurrenceConsumer,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxAckPending: 1,
		MaxDeliver:    OccurrenceMaxDeliver,
		BackOff:       cfg.backOff,
	})
	if err != nil {
		return nil, fmt.Errorf("create consumer: %w", err)
	}
	return &OccurrenceStream{nc: nc, js: js, cons: cons, backOff: cfg.backOff}, nil
}

// Publish は出来事を stream に積み、保存の ack を待つ。同じ id は窓の間 1 件にまとめられる。
// サーバの max_payload を超える出来事は何度送っても届かないので、outbox.ErrUnsendable で包んで返す。
func (s *OccurrenceStream) Publish(ctx context.Context, id uuid.UUID, payload []byte) error {
	if _, err := s.js.Publish(ctx, OccurrenceSubject, payload, jetstream.WithMsgID(id.String())); err != nil {
		if errors.Is(err, nats.ErrMaxPayload) {
			return fmt.Errorf("publish occurrence: %w: %w", outbox.ErrUnsendable, err)
		}
		return fmt.Errorf("publish occurrence: %w", err)
	}
	return nil
}

// Consume は ctx が終わるまで、出来事を 1 件ずつ取り出して h を呼ぶ。
// h が nil を返せば Ack、エラーなら BackOff の待ち時間を付けて Nak する。
// 素の Nak はすぐに届け直され、consumer の BackOff が効かないため、待ち時間は Nak に自分で渡す。
// 最後の配信で h が失敗したときは、届け直しが無いので Term して stream に残さない。
// consumer や stream が無い・接続が閉じたなど、待っても直らない失敗はエラーで返す。
func (s *OccurrenceStream) Consume(ctx context.Context, h func(ctx context.Context, d Delivery) error) error {
	for ctx.Err() == nil {
		msg, err := s.cons.Next(jetstream.FetchMaxWait(occurrenceFetchWait))
		if err != nil {
			// 取り出しの要求が出ていない間に consumer や stream が消えると、次の pull は削除の知らせではなく
			// no responders になる。leader の交代中など一時的にも出うるので、有無を確かめ、確かめられなければ取り直す。
			if errors.Is(err, nats.ErrNoResponders) {
				if _, ierr := s.cons.Info(ctx); isPermanentConsumeError(ierr) {
					err = ierr
				}
			}
			if isPermanentConsumeError(err) {
				return fmt.Errorf("consume occurrences: %w", err)
			}
			// 空・待ち時間切れ・他の worker が処理中(MaxAckPending)・再接続中などの一時的な失敗は、少し置いて取り直す。
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		if err := s.handle(ctx, msg, h); err != nil {
			return err
		}
	}
	return nil
}

// isPermanentConsumeError は、待っても直らない失敗(consumer や stream が無い、接続が閉じた・閉じつつある)かを返す。
func isPermanentConsumeError(err error) bool {
	return errors.Is(err, nats.ErrConnectionClosed) ||
		errors.Is(err, nats.ErrConnectionDraining) ||
		errors.Is(err, jetstream.ErrConsumerNotFound) ||
		errors.Is(err, jetstream.ErrConsumerDeleted) ||
		errors.Is(err, jetstream.ErrStreamNotFound) ||
		errors.Is(err, jetstream.ErrJetStreamNotEnabled)
}

func (s *OccurrenceStream) handle(ctx context.Context, msg jetstream.Msg, h func(ctx context.Context, d Delivery) error) error {
	meta, err := msg.Metadata()
	if err != nil {
		return fmt.Errorf("read occurrence metadata: %w", err)
	}
	// 上限を超える値は届かないが、整数の変換が安全なように上限で止める。
	attempt := OccurrenceMaxDeliver
	if meta.NumDelivered < OccurrenceMaxDeliver {
		attempt = int(meta.NumDelivered)
	}
	d := Delivery{Payload: msg.Data(), Attempt: attempt, Final: attempt >= OccurrenceMaxDeliver}

	// h が AckWait(BackOff の先頭)より長くかかっても、別の worker に重ねて配られないようにする。
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(max(s.backOff[0]/2, time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_ = msg.InProgress()
			}
		}
	}()
	herr := h(ctx, d)
	close(stop)
	<-finished

	switch {
	case herr == nil:
		if err := msg.Ack(); err != nil {
			return fmt.Errorf("ack occurrence: %w", err)
		}
	case d.Final:
		if err := msg.Term(); err != nil {
			return fmt.Errorf("term occurrence: %w", err)
		}
	default:
		if err := msg.NakWithDelay(s.backOff[min(attempt-1, len(s.backOff)-1)]); err != nil {
			return fmt.Errorf("nak occurrence: %w", err)
		}
	}
	return nil
}

// Close は送り切ってから接続を閉じる。
func (s *OccurrenceStream) Close() error {
	if err := s.nc.Drain(); err != nil && !errors.Is(err, nats.ErrConnectionClosed) {
		return fmt.Errorf("drain event bus: %w", err)
	}
	return nil
}
