// Package eventbus は複数台の間でイベントを運ぶメッセージ基盤への接続を提供する。
// 使う基盤は URL のスキームで選ぶ。基盤固有の型はこのパッケージの外に出さない。
// 基盤から届いたイベントを手元の realtime.Broker へ配る Relay もここに置く。
package eventbus

import (
	"fmt"
	"net/url"
)

// Conn はメッセージ基盤への接続。Relay が使う。
type Conn interface {
	// Publish は topic へ payload を送る。
	Publish(topic string, payload []byte) error
	// Subscribe は topic を購読する。購読が基盤に届いてから返る。
	// onInterrupt は取りこぼしがありえるとき(接続断・再接続)に呼ばれる。
	Subscribe(topic string, onMessage func([]byte), onInterrupt func()) (func() error, error)
	// Close は未送信分を送り切り、閉じ終えてから返る。
	Close() error
}

// Open は rawURL のスキームで実装を選んで接続する。対応しているのは nats:// のみ。
func Open(rawURL string) (Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse event bus url: %w", err)
	}
	if u.Scheme != "nats" {
		return nil, fmt.Errorf("unsupported event bus scheme %q", u.Scheme)
	}
	c, err := openNATS(rawURL)
	if err != nil {
		return nil, err
	}
	return c, nil
}
