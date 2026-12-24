// Package reqcancel は、クライアントが要求を中断したことによるエラーかを見分ける。
package reqcancel

import (
	"context"
	"errors"
	"log/slog"
)

// ByClient は err が、要求の context(ctx)がクライアントの中断(context.Canceled)で終わったために起きたエラーかを返す。
// err が context.Canceled を包み、かつ ctx 自身も Canceled で終わっているときだけ true にする。
// サーバ側の時間切れ(context.DeadlineExceeded)や、それ以外の本当の障害は false で、呼び出し側は今までどおり ERROR で記録する。
// 要求の外の context(worker・agent の処理)には使わない。
func ByClient(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled)
}

// LogError は要求の処理中に起きた err を ERROR で記録する。ただしクライアントが要求を中断したことによるエラー
// (ByClient)は、障害ではないので ERROR にせず DEBUG で記録する。本番のログは
// INFO 以上なので、中断は出ない。args は slog と同じ属性(キーと値の組)。
func LogError(ctx context.Context, msg string, err error, args ...any) {
	level := slog.LevelError
	if ByClient(ctx, err) {
		level = slog.LevelDebug
		msg = "request canceled by client: " + msg
	}
	slog.Log(ctx, level, msg, append([]any{"error", err}, args...)...)
}
