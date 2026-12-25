// Package appattachment はタスクへの添付のユースケース。
package appattachment

import (
	"context"
	"io"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/attachment"
)

// File は添付するファイル。Content を ReadSeeker で持つ理由は Storage.Put。
type File struct {
	Name        attachment.FileName
	ContentType attachment.ContentType
	Size        attachment.Size
	Content     io.ReadSeeker
}

// DownloadURL は添付を取得する期限付きの URL。URL はストレージが作った外部の値をそのまま運ぶだけで、
// 中身を検証も加工もしないので、値オブジェクトにしない例外とする。
type DownloadURL struct {
	URL       string
	ExpiresAt time.Time
}

// Storage は添付の中身を置くオブジェクトストレージ。書き込みと削除はトランザクションの中で直接呼ばず、
// app.AfterCommit に登録する。
type Storage interface {
	// Put は r の中身を key に置く。SDK は TLS の無い接続先で seek できない本文を拒むことがあるので io.ReadSeeker で受ける。
	Put(ctx context.Context, key attachment.ObjectKey, r io.ReadSeeker, size attachment.Size, ct attachment.ContentType) error
	// Delete は key のオブジェクトを消す。無くても成功する。
	Delete(ctx context.Context, key attachment.ObjectKey) error
	// PresignGet は key を取得する期限付きの URL を作る。inline ならブラウザで開き、そうでなければ name で保存させる。
	PresignGet(ctx context.Context, key attachment.ObjectKey, name attachment.FileName, inline bool) (DownloadURL, error)
}
