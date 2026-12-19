package appgithub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ExistingAppInput は GitHub に作ってある App を登録する入力。検証前の値で、Service が権限を確かめてから検証する。
type ExistingAppInput struct {
	AppID      int64
	PrivateKey string
}

// RegisterExistingApp は GitHub に作ってある App を、ワークスペース ws の用途 purpose の App として登録する(管理者だけ)。
// 登録した App と、それを入れる GitHub の画面の URL を返す。App ID と秘密鍵で GitHub から App を読み、用途に要る権限と
// イベントが足りなければ ErrValidation。その用途の App がすでにある、その App がどこかに登録済みなら ErrConflict。
// 実装用は、保存の前に App の Webhook の URL と秘密を relaydesk の値に書き換える(保存に失敗しても、Webhook が存在しない
// 登録 ID を向くだけで済む)。レビュー用は Webhook に触らず、実装用の App があり持ち主が同じときだけ登録する(違えば
// ErrValidation)。client secret は受けないので空で保存する。GitHub が要求を受け付けない(4xx)なら ErrValidation
// (rejectedByGitHub)。GitHub はトランザクションの外で呼ぶ。
func (s *Service) RegisterExistingApp(
	ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose, in ExistingAppInput,
) (github.App, string, error) {
	if err := s.requireApps(); err != nil {
		return github.App{}, "", err
	}
	// 権限を入力より先に確かめる(StartAppManifest と同じ)。
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return github.App{}, "", err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return github.App{}, "", err
	}
	appID, err := github.ParseAppID(in.AppID)
	if err != nil {
		return github.App{}, "", err
	}
	pem, err := github.ParsePrivateKeyInput(in.PrivateKey)
	if err != nil {
		return github.App{}, "", err
	}
	if purpose.IsReviewer() {
		// 登録できないと分かっている App で GitHub を呼ばない(持ち主はトランザクションの中で確かめる)。
		if _, _, err := s.repo.FindApp(ctx, ws); err != nil {
			return github.App{}, "", noImplementerApp(err)
		}
	}
	app, grants, err := s.apps.Inspect(ctx, appID, pem)
	if err != nil {
		return github.App{}, "", rejectedByGitHub(err)
	}
	if missing := github.MissingGrants(purpose, grants); len(missing) > 0 {
		return github.App{}, "", fmt.Errorf("%w: github app lacks permissions: %s", domain.ErrValidation, strings.Join(missing, ", "))
	}
	// Webhook を書き換える前に、ほかで登録済みの App でないことを確かめる(その Webhook を奪わないため)。
	if err := s.canRegister(ctx, actor, ws, purpose); err != nil {
		return github.App{}, "", err
	}
	used, err := s.repo.AppIDRegistered(ctx, app.AppID)
	if err != nil {
		return github.App{}, "", err
	}
	if used {
		return github.App{}, "", fmt.Errorf("%w: github app is already registered", domain.ErrConflict)
	}
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		return github.App{}, "", err
	}
	app.Registration, app.WorkspaceID, app.Purpose = reg, ws, purpose
	secrets := AppSecrets{PrivateKey: pem}
	if !purpose.IsReviewer() {
		if secrets.WebhookSecret, err = newWebhookSecret(); err != nil {
			return github.App{}, "", err
		}
		if err := s.apps.SetWebhook(ctx, app.AppID, pem, github.WebhookURL(s.cfg.PublicURL, reg), secrets.WebhookSecret); err != nil {
			return github.App{}, "", rejectedByGitHub(err)
		}
	}
	sealed, err := s.seal(reg, secrets)
	if err != nil {
		return github.App{}, "", err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if purpose.IsReviewer() {
			// 実装用の App の行を最初に押さえる(saveConvertedApp と同じロック順)。
			if err := s.requireSameOwner(ctx, app); err != nil {
				return err
			}
		}
		if err := s.canRegister(ctx, actor, ws, purpose); err != nil {
			return err
		}
		// 同時に同じ App を登録したときは、App ID の一意制約で ErrConflict になる。2 つのワークスペースが同時に登録すると、
		// どちらも事前の確かめを通って PATCH するので、PATCH の順によっては、保存に負けた側の URL と秘密が GitHub に残り、
		// 勝った側の Webhook が止まる。勝った側が鍵を入れ替えれば(URL と秘密を PATCH し直すので)直る。窓は小さく、
		// spec のとおり許容する(同時の登録は 409)。
		return s.repo.SaveApp(ctx, app, actor, sealed)
	})
	if err != nil {
		return github.App{}, "", err
	}
	return app, s.installURL(app), nil
}

// RotatePrivateKey はワークスペース ws の用途 purpose の App の秘密鍵を privateKey に入れ替える(管理者だけ)。入れ替えた
// App と、それを入れる GitHub の画面の URL を返す。その用途の App が無ければ(鍵の入力より先に確かめて)ErrNotFound。
// 封じた秘密を開けられない登録では GitHub を呼ばずに失敗する。新しい鍵で GitHub から App を読み、登録済みの App と ID が
// 違う・持ち主が変わったなら ErrValidation。スラッグ・名前・URL・client ID・持ち主のログイン名は GitHub の今の値にする
// (App.Refreshed)。実装用は新しい Webhook の秘密を作り、新しい鍵で Webhook の URL(今の登録 ID のもの)と秘密を設定して
// から保存する。レビュー用は Webhook に触らず、封じた Webhook の秘密を残す。client secret はどちらも残す。GitHub が要求を
// 受け付けない(4xx)なら ErrValidation(rejectedByGitHub)。GitHub はトランザクションの外で呼び、保存の前に登録をロック
// して読み直す。その間に登録が替わっていれば ErrConflict。
func (s *Service) RotatePrivateKey(
	ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose, privateKey string,
) (github.App, string, error) {
	if err := s.requireApps(); err != nil {
		return github.App{}, "", err
	}
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return github.App{}, "", err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return github.App{}, "", err
	}
	find := s.repo.FindApp
	if purpose.IsReviewer() {
		find = s.repo.FindReviewerApp
	}
	current, sealed, err := find(ctx, ws)
	if err != nil {
		return github.App{}, "", err
	}
	pem, err := github.ParsePrivateKeyInput(privateKey)
	if err != nil {
		return github.App{}, "", err
	}
	// 開けられない登録なら、GitHub の Webhook の秘密を書き換える前に失敗させる(開けた値はトランザクションの中で読み直す)。
	if _, err := s.open(current.Registration, sealed); err != nil {
		return github.App{}, "", err
	}
	// ID と鍵が組にならない(別の App の鍵)なら、Inspect が ErrValidation を返す。
	inspected, _, err := s.apps.Inspect(ctx, current.AppID, pem)
	if err != nil {
		return github.App{}, "", rejectedByGitHub(err)
	}
	if !current.SameOwner(inspected) {
		// 移管された App はインストールの扱いが変わるので、入れ替えでは受けない。
		return github.App{}, "", fmt.Errorf("%w: github app owner has changed", domain.ErrValidation)
	}
	webhookSecret := ""
	if !purpose.IsReviewer() {
		if webhookSecret, err = newWebhookSecret(); err != nil {
			return github.App{}, "", err
		}
		// 今の登録 ID の URL を設定し直すので、URL がずれていても正しい値に戻る。
		if err := s.apps.SetWebhook(ctx, current.AppID, pem, github.WebhookURL(s.cfg.PublicURL, current.Registration), webhookSecret); err != nil {
			return github.App{}, "", rejectedByGitHub(err)
		}
	}
	var updated github.App
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		locked, sealed, err := s.repo.FindAppForUpdate(ctx, ws, purpose)
		if err != nil {
			return err
		}
		if locked.Registration != current.Registration || locked.AppID != current.AppID {
			return fmt.Errorf("%w: github app was replaced during the key rotation", domain.ErrConflict)
		}
		secrets, err := s.open(locked.Registration, sealed)
		if err != nil {
			return err
		}
		secrets.PrivateKey = pem
		if !purpose.IsReviewer() {
			secrets.WebhookSecret = webhookSecret
		}
		resealed, err := s.seal(locked.Registration, secrets)
		if err != nil {
			return err
		}
		refreshed := locked.Refreshed(inspected)
		if err := s.repo.UpdateApp(ctx, refreshed, resealed); err != nil {
			return err
		}
		updated = refreshed
		return nil
	})
	if err != nil {
		return github.App{}, "", err
	}
	return updated, s.installURL(updated), nil
}

// rejectedByGitHub は、既存の App の登録と鍵の入れ替えで GitHub が要求を受け付けなかった(github.ErrRejected。PUBLIC_URL を
// Webhook の URL に受けない 422 など)エラーを ErrValidation にして、理由(GitHub のステータス)を利用者に見せる。利用者が
// 入力や設定を直せば通る失敗なので、500 の固定文言にしない。error-handling の「Service は詰め替えない」の例外で、ここ
// (Apps.Inspect・Apps.SetWebhook の呼び出し)だけで使う。Apps の実装は、このエラーの文に鍵・JWT・GitHub の本文を入れず、
// 操作とステータスだけを入れる。呼び出しの上限(github.ErrRateLimited)と分類の無い失敗(5xx など)はそのまま返す。
func rejectedByGitHub(err error) error {
	if errors.Is(err, github.ErrRejected) {
		return fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return err
}
