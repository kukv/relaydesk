package appuser

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Repository は利用者の永続化。不在は domain.ErrNotFound、一意制約違反は domain.ErrConflict を返す。
type Repository interface {
	FindBySubject(ctx context.Context, sub user.AuthSubject) (user.User, error)
	// FindBySubjectForUpdate はトランザクションの中で行を FOR UPDATE で読む。読んだ値を書き戻す更新が、
	// 同時の管理者権限の変更を巻き戻さないようにする。
	FindBySubjectForUpdate(ctx context.Context, sub user.AuthSubject) (user.User, error)
	FindByID(ctx context.Context, id user.ID) (user.User, error)
	// FindByVerifiedEmail は確認済みのメールアドレスが一致する利用者を返す。複数いれば最後に更新された人。
	FindByVerifiedEmail(ctx context.Context, email user.Email) (user.User, error)
	// Save は ID が同じ利用者を上書きし、無ければ作る。
	Save(ctx context.Context, u user.User) error
	// CreateIfSubjectAbsent は u を新しく足し、同じ subject の利用者がすでにいれば何もしない。足したかどうかを返す。
	// 同じ subject を同時に足しに来ても一意制約のエラーにしない(後の方は先の方のコミットを待って false になる)。
	// appworkspace.Service.EnsureServiceAccount だけが呼ぶ。
	CreateIfSubjectAbsent(ctx context.Context, u user.User) (bool, error)
	CountSystemAdmins(ctx context.Context) (int, error)
	ListSystemAdmins(ctx context.Context) ([]user.User, error)
	// LockSystemAdmins はトランザクションの中でシステム管理者の行を FOR UPDATE で読む。
	LockSystemAdmins(ctx context.Context) ([]user.User, error)
	// ListDisabled は無効の利用者の一覧を返す。
	ListDisabled(ctx context.Context) ([]user.User, error)
}

// UserDisabledHook は利用者を無効にしたときに呼ばれる。無効にする操作と同じトランザクションの中で呼び、
// エラーを返すと無効にする操作ごとロールバックする(OAuth の接続を切る、など)。
type UserDisabledHook func(ctx context.Context, target user.ID) error
