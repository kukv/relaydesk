package appproject

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// WorkRepoRepository はプロジェクトの作業するリポジトリの永続化(infra/db の WorkRepoRepository が満たす)。
type WorkRepoRepository interface {
	// Create は登録を保存する。同じプロジェクトに同じリポジトリがあれば ErrConflict。
	Create(ctx context.Context, ps access.ProjectScope, w project.WorkRepository) error
	// FindForUpdate はスコープのプロジェクトの登録の行を FOR UPDATE で読む。無い・別のプロジェクトのものなら ErrNotFound。
	FindForUpdate(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error)
	// Find はスコープのプロジェクトの登録を、行を押さえずに読む。無い・別のプロジェクトのものなら ErrNotFound。
	Find(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error)
	// Save は説明とイメージを上書きする。別のプロジェクトのものは ErrNotFound。
	Save(ctx context.Context, ps access.ProjectScope, w project.WorkRepository) error
	// Delete は登録を消す。無い・別のプロジェクトのものなら ErrNotFound。
	Delete(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error
	// List はスコープのプロジェクトの登録を名前の順に返す。無ければ空のスライス。
	List(ctx context.Context, ps access.ProjectScope) ([]project.WorkRepository, error)
	// ListForWorker はワークスペース ws のプロジェクト p の登録を名前の順に返す。生のワークスペース ID を受けるのは、
	// 主体を持たない agent(3-A3 のエージェントの作業)がスコープを作れないため。WorkRepositoriesFor だけが呼び、
	// 読んだ値を利用者に返さない。
	ListForWorker(ctx context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error)
	// ProjectsOfRepositoryForWorker はワークスペース ws で GitHub のリポジトリ repo を登録しているプロジェクトの ID を、
	// ID の順に返す。無ければ空のスライス。可視性は見ない。生のワークスペース ID を受ける理由は ListForWorker と同じで、
	// RepositoryUsableBy だけが呼び、読んだ値を利用者に返さない。
	ProjectsOfRepositoryForWorker(ctx context.Context, ws workspace.ID, repo int64) ([]project.ID, error)
	// RelinkForWorker はワークスペース ws の登録 w のインストールと名前を installation と fullName に変える。w を読んだとき
	// からインストールが変わった・消えた登録には何もしない(新しい値を潰さないため)。生のワークスペース ID を受ける理由は
	// ListForWorker と同じで、Relink だけが呼ぶ。
	RelinkForWorker(ctx context.Context, ws workspace.ID, w project.WorkRepository, installation int64, fullName string) error
}

// RepoResolver はワークスペースの GitHub App で見えるリポジトリを探す(appgithub.Service が満たす)。ResolveRepository
// (名前で)と ResolveRepositoryByID(GitHub のリポジトリの ID で)は GitHub の API を呼ぶので、トランザクションの外で呼ぶ。
// 見つからなければ ErrValidation。
type RepoResolver interface {
	ResolveRepository(ctx context.Context, ws workspace.ID, fullName string) (appgithub.RepositoryChoice, error)
	ResolveRepositoryByID(ctx context.Context, ws workspace.ID, id int64) (appgithub.RepositoryChoice, error)
	// HasInstallation は installation が今の App のインストールとして記録されているかを返す(GitHub は呼ばない)。
	HasInstallation(ctx context.Context, ws workspace.ID, installation int64) (bool, error)
}

// WorkRepoDeletedHook は作業するリポジトリの登録を消したときに、消すのと同じトランザクションの中で呼ばれる。
// エラーを返すと消す操作ごとロールバックする。
type WorkRepoDeletedHook interface {
	WorkRepoDeleted(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error
}

// WorkRepoService はプロジェクトの作業するリポジトリのユースケース。登録・変更・削除はプロジェクトの持ち主
// (PermProjectManage)、一覧はプロジェクトが見える人。appgithub.Service が Service を受け取るので、Service とは別に組む。
type WorkRepoService struct {
	projects  *Service
	repo      WorkRepoRepository
	resolver  RepoResolver
	tx        app.TxRunner
	onDeleted []WorkRepoDeletedHook
}

// NewWorkRepoService は Service を組む。onDeleted は登録を消したときに、消すのと同じトランザクションの中で順に呼ぶ。
// DeleteWorkRepository を呼ぶ実体(HTTP の cmd/relaydesk/main.go)は、自動修正の設定をオフにする
// AutofixWorkRepoDeletionHook を必ず渡す。agent(cmd/relaydesk/agent.go)は Relink と WorkRepositoriesFor だけを使い
// 削除に届かないので、フック無しで組む。
func NewWorkRepoService(projects *Service, repo WorkRepoRepository, resolver RepoResolver, tx app.TxRunner, onDeleted ...WorkRepoDeletedHook) *WorkRepoService {
	return &WorkRepoService{projects: projects, repo: repo, resolver: resolver, tx: tx, onDeleted: slices.Clone(onDeleted)}
}

// WorkRepoInput は作業するリポジトリを登録する入力。SandboxImage が空なら既定のイメージ。
type WorkRepoInput struct {
	FullName, Description, SandboxImage string
}

// WorkRepoPatch は作業するリポジトリを変える入力。nil の項目は変えない。
type WorkRepoPatch struct {
	Description, SandboxImage *string
}

// ListWorkRepositories はプロジェクトの作業するリポジトリを名前の順に返す。見られないプロジェクトは ErrNotFound。
func (s *WorkRepoService) ListWorkRepositories(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID) ([]project.WorkRepository, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, p)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.List(ctx, ps)
}

// CreateWorkRepository はプロジェクトに作業するリポジトリを登録する。権限を確かめてから、トランザクションの外で
// GitHub からリポジトリを探し(無ければ ErrValidation)、見つけた ID・インストール・GitHub の名前で保存する。
// 保存の前に、ロックした後の状態で権限を確かめ直す。
func (s *WorkRepoService) CreateWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, in WorkRepoInput) (project.WorkRepository, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, p)
	if err != nil {
		return project.WorkRepository{}, err
	}
	if err := ps.Require(access.PermProjectManage); err != nil {
		return project.WorkRepository{}, err
	}
	desc, err := project.NewWorkRepoDescription(in.Description)
	if err != nil {
		return project.WorkRepository{}, err
	}
	image, err := project.NewSandboxImage(in.SandboxImage)
	if err != nil {
		return project.WorkRepository{}, err
	}
	repo, err := s.resolver.ResolveRepository(ctx, ws, in.FullName)
	if err != nil {
		return project.WorkRepository{}, err
	}
	var created project.WorkRepository
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.lockedManageScope(ctx, actor, ws, p)
		if err != nil {
			return err
		}
		w, err := project.NewWorkRepository(ps, repo.ID, repo.FullName, repo.InstallationID, desc, image)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, ps, w); err != nil {
			return err
		}
		created = w
		return nil
	})
	if err != nil {
		return project.WorkRepository{}, err
	}
	return created, nil
}

// UpdateWorkRepository は作業するリポジトリの説明とイメージのうち、渡したものを変える。
func (s *WorkRepoService) UpdateWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, id project.WorkRepositoryID,
	in WorkRepoPatch,
) (project.WorkRepository, error) {
	var saved project.WorkRepository
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.lockedManageScope(ctx, actor, ws, p)
		if err != nil {
			return err
		}
		w, err := s.repo.FindForUpdate(ctx, ps, id)
		if err != nil {
			return err
		}
		desc, image, err := patchWorkRepo(w, in)
		if err != nil {
			return err
		}
		if w, err = w.Update(ps, desc, image); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, ps, w); err != nil {
			return err
		}
		saved = w
		return nil
	})
	if err != nil {
		return project.WorkRepository{}, err
	}
	return saved, nil
}

func patchWorkRepo(w project.WorkRepository, in WorkRepoPatch) (string, string, error) {
	desc, image := w.Description, w.SandboxImage
	var err error
	if in.Description != nil {
		if desc, err = project.NewWorkRepoDescription(*in.Description); err != nil {
			return "", "", err
		}
	}
	if in.SandboxImage != nil {
		if image, err = project.NewSandboxImage(*in.SandboxImage); err != nil {
			return "", "", err
		}
	}
	return desc, image, nil
}

// DeleteWorkRepository は作業するリポジトリの登録を消し、同じトランザクションでフックを呼ぶ(その登録を指す自動修正の
// 設定をオフにする、など)。GitHub のリポジトリには触れない。
func (s *WorkRepoService) DeleteWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, id project.WorkRepositoryID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.lockedManageScope(ctx, actor, ws, p)
		if err != nil {
			return err
		}
		w, err := s.repo.FindForUpdate(ctx, ps, id)
		if err != nil {
			return err
		}
		if err := w.CanDelete(ps); err != nil {
			return err
		}
		if err := s.repo.Delete(ctx, ps, id); err != nil {
			return err
		}
		for _, h := range s.onDeleted {
			if err := h.WorkRepoDeleted(ctx, ps, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// WorkRepositoriesFor はワークスペース ws のプロジェクト p の作業するリポジトリを返す。主体を持たない agent
// (3-A3 のエージェントの作業)のための内部用で、HTTP には出さない。可視性は見ない。
func (s *WorkRepoService) WorkRepositoriesFor(ctx context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error) {
	return s.repo.ListForWorker(ctx, ws, p)
}

// RepositoryUsableBy は、依頼者 actor がワークスペース ws の GitHub のリポジトリ repo を、登録の無いまま(タスクに紐づいた
// PR のリポジトリとして)扱ってよいかを返す。ワークスペースのどこかのプロジェクトがそのリポジトリを登録していて、
// actor がそのどれも見られないときだけ false(別のプロジェクトへ移したタスクで、元のプロジェクトから外れた人を通さない
// ため)。誰も登録していなければ true。見られるかは ProjectScope(人の可視性。ワークスペースの管理者も例外にしない)で
// 確かめる。主体を持たない agent(appagentrun.Tools の targetRepo)のための内部用で、HTTP には出さない。
// 呼び出し元は、false の理由(登録があること)を利用者に明かしてはならない。
func (s *WorkRepoService) RepositoryUsableBy(ctx context.Context, actor user.ID, ws workspace.ID, repo int64) (bool, error) {
	ids, err := s.repo.ProjectsOfRepositoryForWorker(ctx, ws, repo)
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		return true, nil
	}
	for _, id := range ids {
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if errors.Is(err, domain.ErrNotFound) { // 見られない(メンバーでない・非公開で参加者でない)。
			continue
		}
		if err != nil {
			return false, err
		}
		if ps.Require(access.PermProjectRead) == nil {
			return true, nil
		}
	}
	return false, nil
}

// LinksByKeyFrom は、タスクのキーを書いたプルリクエストのうち GitHub のリポジトリ repo のものを、作者を問わずに
// プロジェクト p へ紐づけてよいか(project.Project.LinksByKeyFrom)を返す。プロジェクトが無ければ ErrNotFound。主体を持たない
// worker の GitHub の取り込み(appgithub.Ingestor)だけが、取り込みのトランザクションの中で呼ぶ。利用者には返さない。
func (s *WorkRepoService) LinksByKeyFrom(ctx context.Context, ws workspace.ID, p project.ID, repo github.RepositoryID) (bool, error) {
	ps, err := s.projects.AutomationScope(ctx, ws, p)
	if err != nil {
		return false, err
	}
	proj, err := s.projects.repo.Find(ctx, ps.Workspace(), p)
	if err != nil {
		return false, err
	}
	repos, err := s.repo.List(ctx, ps)
	if err != nil {
		return false, err
	}
	return proj.LinksByKeyFrom(repos, int64(repo)), nil
}

// Relink は登録 w のインストールが今の App のもの(DB の記録)でなければ、GitHub から同じ ID のリポジトリを探し、今の
// インストールと名前を保存して、保存した後の登録を返す(App を作り直した・入れ直した後も使えるように)。今のものなら
// GitHub を呼ばずに w を返す。GitHub を読む間に登録が変わっていれば上書きせず、変わった後の値を返す。登録が消えていれば
// ErrNotFound、App からリポジトリが見えなければ ErrValidation。GitHub の API を呼びうるので、トランザクションの外で呼ぶ。
//
// 主体を持たない agent(appagentrun.Tools)のための内部用で、w は run のワークスペースとプロジェクトで
// WorkRepositoriesFor から読んだものを渡す。HTTP には出さず、権限は見ない。
func (s *WorkRepoService) Relink(ctx context.Context, ws workspace.ID, w project.WorkRepository) (project.WorkRepository, error) {
	current, err := s.resolver.HasInstallation(ctx, ws, w.InstallationID)
	if err != nil {
		return project.WorkRepository{}, err
	}
	if current {
		return w, nil
	}
	repo, err := s.resolver.ResolveRepositoryByID(ctx, ws, w.GitHubRepositoryID)
	if err != nil {
		return project.WorkRepository{}, err
	}
	if err := s.repo.RelinkForWorker(ctx, ws, w, repo.InstallationID, repo.FullName); err != nil {
		return project.WorkRepository{}, err
	}
	// 登録を外して入れ直すと登録の ID が変わるので、リポジトリの ID で読み直す(同じプロジェクトに 1 つだけ)。
	saved, err := s.WorkRepositoriesFor(ctx, ws, w.ProjectID)
	if err != nil {
		return project.WorkRepository{}, err
	}
	for _, x := range saved {
		if x.GitHubRepositoryID == w.GitHubRepositoryID {
			return x, nil
		}
	}
	return project.WorkRepository{}, fmt.Errorf("%w: work repository", domain.ErrNotFound)
}

// lockedManageScope はワークスペースの行を FOR SHARE、プロジェクトの行を FOR UPDATE で押さえ、ロックした後の
// 状態で ProjectScope を作り直して返す(待つ間にオーナーを移された・非公開にされたときに、失った権限で書かないため)。
// PermProjectManage が無ければ ErrForbidden(入力の検証や登録の有無より先に返す)。集約もあらためて確かめる。
// トランザクションの中で呼ぶ。
func (s *Service) lockedManageScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	ps, _, err := s.lockedManage(ctx, actor, ws, id)
	return ps, err
}

// lockedManage は lockedManageScope と同じに確かめ、FOR UPDATE で読んだプロジェクトも返す。
func (s *Service) lockedManage(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, project.Project, error) {
	r, err := s.lockedResolve(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	p, err := s.repo.FindForUpdate(ctx, r.ps)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	ps, err := grant(r.ps.Workspace(), p, r.myTeams)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	if err := ps.Require(access.PermProjectManage); err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	return ps, p, nil
}
