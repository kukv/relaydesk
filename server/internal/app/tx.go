// Package app はユースケース層。
package app

import "context"

// TxRunner は fn を 1 つのトランザクションで実行する。fn が error を返したらロールバックする。
// ctx にすでにトランザクションが載っている(ネストした)場合は新しく開かず、外側のトランザクションに参加する。
// その場合のコミット・ロールバックは外側が決める。
type TxRunner interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}
