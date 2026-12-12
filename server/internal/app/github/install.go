package appgithub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// intentLifetime はインストールの開始の記録が失効するまでの長さ。
const intentLifetime = 10 * time.Minute

// Settings は GitHub App の設定のうち、Service が使うもの。Enabled が false なら API を呼ばない(API は nil でよい)。
// PublicURL は relaydesk の公開 URL(末尾の / なし)で、App の Manifest に入れる。
type Settings struct {
	Enabled                bool
	WebURL, Slug, ClientID string
	PublicURL              string
}

// Deps は Service が使うもの。Apps と Sealer は App ごとの連携が無効なら nil で、そのとき App の登録・削除は
// ErrNotFound になる。
type Deps struct {
	Repo     Repository
	API      API
	Apps     Apps
	Sealer   Sealer
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLinker
	Tx       app.TxRunner
	Events   app.Publisher
	Config   Settings
	Now      func() time.Time
}

// Service は GitHub 連携のユースケース。GitHub の API はトランザクションの外で呼び、結果を持ってからトランザクションを開く。
type Service struct {
	repo     Repository
	api      API
	apps     Apps
	sealer   Sealer
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLinker
	tx       app.TxRunner
	events   app.Publisher
	cfg      Settings
	now      func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, api: d.API, apps: d.Apps, sealer: d.Sealer, scopes: d.Scopes, projects: d.Projects, tasks: d.Tasks, tx: d.Tx, events: d.Events, cfg: d.Config, now: d.Now,
	}
}

// Integration はワークスペースの GitHub 連携の様子。App はワークスペースに登録した App(無ければ nil)、InstallURL は
// その App を入れる GitHub の画面の URL(App が無ければ空)。
type Integration struct {
	Enabled, CanManage bool
	App                *github.App
	InstallURL         string
	Installations      []InstallationView
}

// Candidate は OAuth の戻りで確かめた、結べるインストールの候補。BoundHere は intent のワークスペースに、
// BoundElsewhere は別のワークスペースに結ばれている印。
type Candidate struct {
	Installation   github.Installation
	BoundHere      bool
	BoundElsewhere bool
}

// Integration はワークスペースの GitHub 連携を返す(メンバーなら誰でも)。無効ならインストールを読まない。App は
// App ごとの連携が有効なときだけ読む。
func (s *Service) Integration(ctx context.Context, actor user.ID, ws workspace.ID) (Integration, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return Integration{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return Integration{}, err
	}
	if !s.cfg.Enabled && !s.appsEnabled() {
		return Integration{Installations: []InstallationView{}}, nil
	}
	ins, err := s.repo.Installations(ctx, scope)
	if err != nil {
		return Integration{}, err
	}
	out := Integration{Enabled: true, CanManage: scope.Role().Can(access.PermWorkspaceConfigure), Installations: ins}
	if !s.appsEnabled() {
		return out, nil
	}
	app, _, err := s.repo.FindApp(ctx, ws)
	switch {
	case err == nil:
		out.App = &app
		out.InstallURL = s.webURL() + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"
	case !errors.Is(err, domain.ErrNotFound):
		return Integration{}, err
	}
	return out, nil
}

// StartInstall は GitHub App のインストールを始める(管理者だけ)。intent を書き、インストールの URL を返す。
func (s *Service) StartInstall(ctx context.Context, actor user.ID, ws workspace.ID) (string, error) {
	if err := s.start(ctx, actor, ws); err != nil {
		return "", err
	}
	return s.webURL() + "/apps/" + url.PathEscape(s.cfg.Slug) + "/installations/new", nil
}

// StartConnect はインストール済みのアカウントの接続を始める(管理者だけ)。intent を書き、OAuth の URL を返す。
func (s *Service) StartConnect(ctx context.Context, actor user.ID, ws workspace.ID) (string, error) {
	if err := s.start(ctx, actor, ws); err != nil {
		return "", err
	}
	return s.webURL() + "/login/oauth/authorize?" + url.Values{"client_id": {s.cfg.ClientID}}.Encode(), nil
}

func (s *Service) webURL() string { return strings.TrimRight(s.cfg.WebURL, "/") }

func (s *Service) start(ctx context.Context, actor user.ID, ws workspace.ID) error {
	if err := s.requireEnabled(); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		return s.repo.CreateIntent(ctx, Intent{
			ID: uuid.Must(uuid.NewV7()), User: actor, Workspace: ws, ExpiresAt: s.now().Add(intentLifetime), Verified: []github.Installation{},
		})
	})
}

// VerifyOAuth は OAuth の code を user access token に換え、その利用者が GitHub でアクセスできるインストールを
// 利用者の最新の intent に結べる候補として書き、intent のワークスペースと候補を返す。トークンは保存しない。
// intent が無い(失効した)なら ErrValidation。
func (s *Service) VerifyOAuth(ctx context.Context, actor user.ID, code string) (workspace.ID, []Candidate, error) {
	if err := s.requireEnabled(); err != nil {
		return workspace.ID{}, nil, err
	}
	intent, err := s.latestIntent(ctx, actor)
	if err != nil {
		return workspace.ID{}, nil, err
	}
	token, err := s.api.ExchangeCode(ctx, code)
	if err != nil {
		return workspace.ID{}, nil, err
	}
	ins, err := s.api.UserInstallations(ctx, token)
	if err != nil {
		return workspace.ID{}, nil, err
	}
	var bound map[github.InstallationID]workspace.ID
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.SetVerified(ctx, intent.ID, ins); err != nil {
			return noIntent(err)
		}
		ids := make([]github.InstallationID, 0, len(ins))
		for _, in := range ins {
			ids = append(ids, in.ID)
		}
		bound, err = s.repo.InstallationWorkspaces(ctx, ids)
		return err
	})
	if err != nil {
		return workspace.ID{}, nil, err
	}
	out := make([]Candidate, 0, len(ins))
	for _, in := range ins {
		ws, ok := bound[in.ID]
		out = append(out, Candidate{Installation: in, BoundHere: ok && ws == intent.Workspace, BoundElsewhere: ok && ws != intent.Workspace})
	}
	return intent.Workspace, out, nil
}

// CompleteInstall はインストール id を、利用者の最新の intent のワークスペースに結ぶ。id は VerifyOAuth で確かめた
// 候補でなければ ErrForbidden(戻りのクエリの ID は偽装できるため)。intent は 1 回だけ使え、無ければ ErrValidation。
// GitHub の API はトランザクションの外で呼び、失敗したら intent を残す。トランザクションの中で intent を消し、
// intent のワークスペースの管理者であることを確かめてから結ぶ。別のワークスペースに結ばれていれば ErrConflict。
func (s *Service) CompleteInstall(ctx context.Context, actor user.ID, id github.InstallationID) (workspace.ID, error) {
	if err := s.requireEnabled(); err != nil {
		return workspace.ID{}, err
	}
	intent, err := s.latestIntent(ctx, actor)
	if err != nil {
		return workspace.ID{}, err
	}
	if !slices.ContainsFunc(intent.Verified, func(in github.Installation) bool { return in.ID == id }) {
		return workspace.ID{}, fmt.Errorf("%w: installation %d is not verified for the user", domain.ErrForbidden, id)
	}
	in, err := s.api.Installation(ctx, int64(id))
	if err != nil {
		return workspace.ID{}, err
	}
	repos, err := s.api.InstallationRepositories(ctx, int64(id))
	if err != nil {
		return workspace.ID{}, err
	}
	in.ID, in.WorkspaceID = id, intent.Workspace
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.TakeIntent(ctx, intent.ID); err != nil {
			return noIntent(err)
		}
		scope, err := s.scopes.Scope(ctx, actor, intent.Workspace)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		return s.repo.BindInstallation(ctx, in, repos)
	})
	if err != nil {
		return workspace.ID{}, err
	}
	return intent.Workspace, nil
}

func (s *Service) requireEnabled() error {
	if !s.cfg.Enabled {
		return fmt.Errorf("%w: github integration is disabled", domain.ErrNotFound)
	}
	return nil
}

func (s *Service) latestIntent(ctx context.Context, actor user.ID) (Intent, error) {
	intent, err := s.repo.LatestIntent(ctx, actor, s.now())
	if err != nil {
		return Intent{}, noIntent(err)
	}
	return intent, nil
}

// noIntent は intent の不在を、リクエストの前提の誤り(ErrValidation)にする。intent はインストールの開始で書く
// 利用者の記録で、無いのは開始していない・失効した・使い終えたため。
func noIntent(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: no pending github install; start it again", domain.ErrValidation)
	}
	return err
}
