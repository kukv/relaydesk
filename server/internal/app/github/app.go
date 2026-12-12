package appgithub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// appIntentLifetime は App の登録の開始の記録が失効するまでの長さ。
const appIntentLifetime = time.Hour

// Sealer は秘密を封じる・開ける(infra/secretbox の Box が満たす)。aad は開けるときにも同じ値が要る。
type Sealer interface {
	Seal(plain, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// AppSecrets は Manifest の変換で GitHub が 1 度だけ返す App の秘密。
type AppSecrets struct {
	ClientSecret, PrivateKey, WebhookSecret string
}

// Apps はワークスペースの App ごとの GitHub の API(infra/githubapi の Apps を cmd で包んだものが満たす)。
type Apps interface {
	// ForApp は App の秘密鍵で API のクライアントを返す。
	ForApp(app github.App, privateKeyPEM string) (API, error)
	// Forget は登録 ID のクライアントを捨てる(登録を消したとき)。
	Forget(id github.AppRegistrationID)
	// ConvertManifest は Manifest の流れで受けた code を App の情報と秘密に換える。GitHub が code を受けなければ
	// ErrValidation。返す App の Registration と WorkspaceID は空。
	ConvertManifest(ctx context.Context, code string) (github.App, AppSecrets, error)
}

// AppManifestInput は App の Manifest を始める入力。Organization は AccountType が組織のときだけ使う。AccountType は
// 検証前の値で、Service が権限を確かめてから検証する。
type AppManifestInput struct {
	AccountType  github.AccountType
	Organization string
	Name         string
}

// sealedSecrets は封じる秘密の JSON の形。
type sealedSecrets struct {
	ClientSecret  string `json:"client_secret"`
	PrivateKey    string `json:"private_key"`
	WebhookSecret string `json:"webhook_secret"`
}

func (s *Service) appsEnabled() bool { return s.apps != nil && s.sealer != nil }

func (s *Service) requireApps() error {
	if !s.appsEnabled() {
		return fmt.Errorf("%w: github app integration is disabled", domain.ErrNotFound)
	}
	return nil
}

// StartAppManifest はワークスペースの App の登録を始める(管理者だけ)。1 時間で失効する intent を書き、GitHub で
// App を作る画面の URL と Manifest(JSON の文字列)を返す。すでに App があれば ErrConflict。
func (s *Service) StartAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, in AppManifestInput) (string, string, error) {
	if err := s.requireApps(); err != nil {
		return "", "", err
	}
	// 権限を入力より先に確かめる(メンバーでなければ 404、管理者でなければ 403 で、入力の誤りの 400 にしない)。
	// 登録済みかはトランザクションの中で確かめる。
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return "", "", err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return "", "", err
	}
	if _, err := github.ParseAccountType(string(in.AccountType)); err != nil {
		return "", "", err
	}
	name, err := github.ParseAppName(in.Name)
	if err != nil {
		return "", "", err
	}
	org := ""
	if in.AccountType.IsOrganization() {
		if org, err = github.ParseLogin(in.Organization); err != nil {
			return "", "", err
		}
	}
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		return "", "", err
	}
	state, err := newState()
	if err != nil {
		return "", "", err
	}
	manifest, err := json.Marshal(github.NewManifest(s.cfg.PublicURL, reg, name))
	if err != nil {
		return "", "", fmt.Errorf("marshal app manifest: %w", err)
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.canRegister(ctx, actor, ws); err != nil {
			return err
		}
		return s.repo.CreateAppIntent(ctx, AppIntent{
			ID: uuid.Must(uuid.NewV7()), User: actor, Workspace: ws, Registration: reg, State: state,
			ExpiresAt: s.now().Add(appIntentLifetime),
		})
	})
	if err != nil {
		return "", "", err
	}
	return github.ManifestURL(s.webURL(), in.AccountType, org, state), string(manifest), nil
}

// CompleteAppManifest は GitHub から戻った code を App に換え、利用者の state の intent のワークスペースに登録する。
// intent が無い(他人の・失効した・使い終えた)なら ErrValidation。GitHub の変換はトランザクションの外で、管理者で
// あることと App がまだ無いことを確かめてから呼び、失敗したら intent を残す。トランザクションの中で intent を消し、
// 同じことを確かめ直してから保存する。
func (s *Service) CompleteAppManifest(ctx context.Context, actor user.ID, code, state string) (workspace.ID, error) {
	if err := s.requireApps(); err != nil {
		return workspace.ID{}, err
	}
	intent, err := s.repo.FindAppIntent(ctx, actor, state, s.now())
	if err != nil {
		return workspace.ID{}, noAppIntent(err)
	}
	if err := s.canRegister(ctx, actor, intent.Workspace); err != nil {
		return workspace.ID{}, err
	}
	app, secrets, err := s.apps.ConvertManifest(ctx, code)
	if err != nil {
		return workspace.ID{}, err
	}
	app.Registration, app.WorkspaceID = intent.Registration, intent.Workspace
	sealed, err := s.seal(app.Registration, secrets)
	if err != nil {
		return workspace.ID{}, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.TakeAppIntent(ctx, intent.ID); err != nil {
			return noAppIntent(err)
		}
		if err := s.canRegister(ctx, actor, intent.Workspace); err != nil {
			return err
		}
		return s.repo.SaveApp(ctx, app, actor, sealed)
	})
	if err != nil {
		// GitHub には App ができている。利用者が GitHub で消せるよう、App の ID とスラッグだけを残す。
		slog.WarnContext(ctx, "github app was created but not registered", "app_id", app.AppID, "slug", app.Slug, "error", err)
		return workspace.ID{}, err
	}
	return intent.Workspace, nil
}

// DeleteApp はワークスペースの App の登録を消す(管理者だけ)。無ければ ErrNotFound。GitHub の App は残る。
func (s *Service) DeleteApp(ctx context.Context, actor user.ID, ws workspace.ID) error {
	if err := s.requireApps(); err != nil {
		return err
	}
	var reg github.AppRegistrationID
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		app, _, err := s.repo.FindApp(ctx, ws)
		if err != nil {
			return err
		}
		reg = app.Registration
		return s.repo.DeleteApp(ctx, ws)
	})
	if err != nil {
		return err
	}
	s.apps.Forget(reg)
	return nil
}

// apiFor はワークスペース ws の App の API を返す。App が無ければ ErrNotFound。
func (s *Service) apiFor(ctx context.Context, ws workspace.ID) (API, github.App, error) {
	if err := s.requireApps(); err != nil {
		return nil, github.App{}, err
	}
	app, sealed, err := s.repo.FindApp(ctx, ws)
	if err != nil {
		return nil, github.App{}, err
	}
	return s.clientFor(app, sealed)
}

// apiForRegistration は登録 id の App の API を返す。App が無ければ ErrNotFound。
func (s *Service) apiForRegistration(ctx context.Context, id github.AppRegistrationID) (API, github.App, error) {
	if err := s.requireApps(); err != nil {
		return nil, github.App{}, err
	}
	app, sealed, err := s.repo.FindAppByRegistration(ctx, id)
	if err != nil {
		return nil, github.App{}, err
	}
	return s.clientFor(app, sealed)
}

func (s *Service) clientFor(app github.App, sealed []byte) (API, github.App, error) {
	secrets, err := s.open(app.Registration, sealed)
	if err != nil {
		return nil, github.App{}, err
	}
	api, err := s.apps.ForApp(app, secrets.PrivateKey)
	if err != nil {
		return nil, github.App{}, err
	}
	return api, app, nil
}

// canRegister は actor がワークスペース ws の管理者で、ws にまだ App が無いことを確かめる。
func (s *Service) canRegister(ctx context.Context, actor user.ID, ws workspace.ID) error {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return err
	}
	_, _, err = s.repo.FindApp(ctx, ws)
	switch {
	case err == nil:
		return fmt.Errorf("%w: github app is already registered", domain.ErrConflict)
	case errors.Is(err, domain.ErrNotFound):
		return nil
	default:
		return err
	}
}

// seal は秘密を JSON にして封じる。追加データは登録 ID の 16 バイト(別の行に写した封を開けないため)。
func (s *Service) seal(reg github.AppRegistrationID, secrets AppSecrets) ([]byte, error) {
	plain, err := json.Marshal(sealedSecrets(secrets)) //nolint:gosec // G117: 封じる直前の秘密で、ログにも応答にも出さない。
	if err != nil {
		return nil, errors.New("marshal app secrets")
	}
	aad := uuid.UUID(reg)
	return s.sealer.Seal(plain, aad[:])
}

// open は seal で封じた秘密を開ける。エラーの文に秘密は入れない。
func (s *Service) open(reg github.AppRegistrationID, sealed []byte) (AppSecrets, error) {
	aad := uuid.UUID(reg)
	plain, err := s.sealer.Open(sealed, aad[:])
	if err != nil {
		return AppSecrets{}, fmt.Errorf("open app secrets of %s: %w", reg, err)
	}
	var v sealedSecrets
	if err := json.Unmarshal(plain, &v); err != nil {
		return AppSecrets{}, fmt.Errorf("decode app secrets of %s", reg)
	}
	return AppSecrets(v), nil
}

// newState は GitHub から戻ったときに照らし合わせる state(32 バイトの乱数を base64url)を作る。
func newState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("generate app manifest state")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// noAppIntent は App の登録の intent の不在を、リクエストの前提の誤り(ErrValidation)にする。無いのは開始して
// いない・失効した・使い終えた・別の利用者のため。
func noAppIntent(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: no pending github app registration; start it again", domain.ErrValidation)
	}
	return err
}
