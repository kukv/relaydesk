// Package app はユースケース層。
package app

import "context"

// TxRunner は fn を 1 つのトランザクションで実行する。fn が error を返したらロールバックする。
// ctx にすでにトランザクションが載っている(ネストした)場合は新しく開かず、外側のトランザクションに参加する。
// その場合のコミット・ロールバックは外側が決める。
// 一番外側は 40P01・40001 で fn をやり直すので、fn は何度呼ばれてもよいように書き、外部への副作用は AfterCommit に登録する。
type TxRunner interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}
