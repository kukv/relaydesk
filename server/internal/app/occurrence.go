package app

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
)

// OccurrenceRecorder は出来事を送信箱に書く。取りこぼさないよう、変更と同じトランザクションの中で呼ぶ
// (app.AfterCommit には載せない)。
type OccurrenceRecorder interface {
	Record(ctx context.Context, o occurrence.Occurrence) error
}

type chainDepthKey struct{}

// WithChainDepth は、これから起こす変更の出来事の段数 depth を ctx に載せる。ルールが変更するときに、処理中の
// 出来事の段数 +1 を載せる。
func WithChainDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, chainDepthKey{}, depth)
}

// ChainDepth は ctx に載った出来事の段数を返す。載っていなければ(人・GitHub 連携の変更)0。
func ChainDepth(ctx context.Context) int {
	d, _ := ctx.Value(chainDepthKey{}).(int)
	return d
}
