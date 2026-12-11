package app

import "context"

type afterCommitKey struct{}

// AfterCommit は fn をコミットの後に呼ぶよう登録する。ctx にコミット後の溜め場が無ければ(トランザクションの外なら)
// すぐ呼ぶ。トランザクションがロールバックしたり再試行したりしたら、その試行で登録した fn は呼ばれない。
// イベントの送信や S3 への書き込み・削除のような外部への副作用はここに登録する。
// fn は ctx 経由で DB を使わない(コミット済みのトランザクションが載ったままのため)。
func AfterCommit(ctx context.Context, fn func()) {
	if fns, ok := ctx.Value(afterCommitKey{}).(*[]func()); ok {
		*fns = append(*fns, fn)
		return
	}
	fn()
}

// WithAfterCommit はコミット後の溜め場を載せた ctx と、溜めた fn を登録順に呼ぶ関数を返す。
// TxRunner の実装(db.Tx とフェイク)だけが使い、コミットに成功したときだけ返した関数を呼ぶ。
func WithAfterCommit(ctx context.Context) (context.Context, func()) {
	fns := &[]func(){}
	return context.WithValue(ctx, afterCommitKey{}, fns), func() {
		for _, fn := range *fns {
			fn()
		}
	}
}
