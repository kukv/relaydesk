package eventbus

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// natsConn は core NATS による Conn の実装(JetStream は使わない)。
type natsConn struct {
	nc *nats.Conn
	// closed は接続が閉じ終わったら close される。
	closed chan struct{}

	mu           sync.Mutex
	nextID       int
	interrupters map[int]func()
}

func openNATS(rawURL string) (*natsConn, error) {
	c := &natsConn{interrupters: map[int]func(){}, closed: make(chan struct{})}
	nc, err := nats.Connect(rawURL,
		nats.Name("relaydesk"),
		// 一時的な断では諦めず、つながるまで再接続し続ける。
		nats.MaxReconnects(-1),
		// 分断などで RST が届かない半開きの接続も、40〜60 秒で断として検知する(既定値の 2 分 × 2 だと数分かかる)。
		nats.PingInterval(20*time.Second),
		nats.MaxPingsOutstanding(2),
		// Close で送り切るのを待つ上限。超えたら未送信分を捨てて閉じる。
		nats.DrainTimeout(5*time.Second),
		nats.ClosedHandler(func(_ *nats.Conn) { close(c.closed) }),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			slog.Warn("event bus disconnected", "error", err)
			c.interrupt()
		}),
		nats.ReconnectHandler(func(_ *nats.Conn) {
			slog.Info("event bus reconnected")
			c.interrupt()
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("connect event bus: %w", err)
	}
	c.nc = nc
	return c, nil
}

func (c *natsConn) Publish(topic string, payload []byte) error {
	return c.nc.Publish(topic, payload)
}

func (c *natsConn) Subscribe(topic string, onMessage func([]byte), onInterrupt func()) (func() error, error) {
	sub, err := c.nc.Subscribe(topic, func(m *nats.Msg) { onMessage(m.Data) })
	if err != nil {
		return nil, fmt.Errorf("subscribe %s: %w", topic, err)
	}
	// 購読がサーバに届いてから返す。直後に他の接続から送られたものを取りこぼさないため。
	if err := c.nc.Flush(); err != nil {
		_ = sub.Unsubscribe()
		return nil, fmt.Errorf("flush subscribe %s: %w", topic, err)
	}
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	c.interrupters[id] = onInterrupt
	c.mu.Unlock()
	return func() error {
		c.mu.Lock()
		delete(c.interrupters, id)
		c.mu.Unlock()
		// 停止時は Close(drain)と前後しうる。drain が購読ごと片付けるので、drain 中・閉じた後の解除は成功とみなす。
		if err := sub.Unsubscribe(); err != nil &&
			!errors.Is(err, nats.ErrConnectionDraining) && !errors.Is(err, nats.ErrConnectionClosed) {
			return err
		}
		return nil
	}, nil
}

func (c *natsConn) Close() error {
	// Drain は裏で送り切って閉じるので、閉じ終わるまで待つ(DrainTimeout で上限がある)。
	if err := c.nc.Drain(); err != nil && !errors.Is(err, nats.ErrConnectionClosed) {
		return fmt.Errorf("drain event bus: %w", err)
	}
	<-c.closed
	return nil
}

// interrupt は登録された全購読に取りこぼしの可能性を知らせる。
func (c *natsConn) interrupt() {
	c.mu.Lock()
	fns := make([]func(), 0, len(c.interrupters))
	for _, fn := range c.interrupters {
		fns = append(fns, fn)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}
