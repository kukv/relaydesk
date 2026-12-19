package appproject

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AutofixRepository はプロジェクトの自動修正の設定の永続化(infra/db の AutofixRepository が満たす)。
type AutofixRepository interface {
	// Find はスコープのプロジェクトの設定を返す。行が無ければオフの既定値。
	Find(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, error)
	// FindForUpdate はトランザクションの中で設定の行を FOR UPDATE で読む。行が無ければオフの既定値。
	FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, error)
	// Save は設定の行を足すか上書きする。作業リポジトリの GitHub のリポジトリ ID も行に写し、同じワークスペースで同じ
	// GitHub のリポジトリをほかのプロジェクトがオンにしていれば ErrConflict(同時にオンにしたときの最後の守り)。
	Save(ctx context.Context, ps access.ProjectScope, s project.AutofixSettings) error
	// EnabledForRepository はワークスペース ws で GitHub のリポジトリ githubRepo をオンにしている設定を返す。アーカイブ済みの
	// プロジェクトの設定は返さない。無ければ ErrNotFound。生のワークスペース ID を受けるのは、worker(主体を持たずスコープを作れない)が TargetFor で引くため。
	// ほかに Update が、管理の権限を確かめた後に、同じリポジトリをほかのプロジェクトがオンにしているかを見るのに呼ぶ
	// (アーカイブ済みのプロジェクトがオンのまま持っていれば、ここでは見えず、Save の一意の守りで ErrConflict になる)。
	EnabledForRepository(ctx context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error)
	// DisableForAgent はワークスペース ws でエージェント a を選んだオンの設定をオフにし、そのプロジェクトの参加者から
	// サービスアカウントを外す。エージェントを消すトランザクションの中(AutofixAgentRemovalHook)だけが呼ぶ。
	DisableForAgent(ctx context.Context, ws workspace.ID, a agent.ID) error
	// DisableForWorkRepository はスコープのプロジェクトで作業リポジトリ id を選んだオンの設定をオフにし、参加者から
	// サービスアカウントを外す。登録を消すトランザクションの中(AutofixWorkRepoDeletionHook)だけが呼ぶ。
	DisableForWorkRepository(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error
}

// AutofixWorkRepos は設定が指す作業リポジトリを読む(infra/db の WorkRepoRepository が満たす)。
type AutofixWorkRepos interface {
	// FindShared はスコープのプロジェクトの登録の行を FOR SHARE で読む。無い・別のプロジェクトのものなら ErrValidation。
	FindShared(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error)
	// ListForWorker はワークスペース ws のプロジェクト p の登録を返す(WorkRepoRepository.ListForWorker)。
	ListForWorker(ctx context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error)
}

// ServiceAccounts はワークスペースのサービスアカウントを用意する・引く(appworkspace.Service が満たす)。
type ServiceAccounts interface {
	// EnsureServiceAccount はサービスアカウントを用意して(無ければ作って member にして)ID を返す。権限を確かめない。
	EnsureServiceAccount(ctx context.Context, ws workspace.ID) (user.ID, error)
	// ServiceAccount はサービスアカウントの ID を返す。まだ無ければ ErrNotFound(作らない)。
	ServiceAccount(ctx context.Context, ws workspace.ID) (user.ID, error)
}

// AgentFinder はワークスペースのエージェントを読む(infra/db の AgentRepository が満たす)。無ければ ErrNotFound。
type AgentFinder interface {
	Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error)
}

// AutofixService はプロジェクトの「Renovate の CI 失敗を自動で直す」設定のユースケース。読むのはプロジェクトが見える人、
// 変えるのはプロジェクトを管理できる人(PermProjectManage)。worker は TargetFor で、オンの設定を引く。
type AutofixService struct {
	projects   *Service
	repo       AutofixRepository
	workRepos  AutofixWorkRepos
	workspaces ServiceAccounts
	agents     AgentFinder
	tx         app.TxRunner
}

func NewAutofixService(projects *Service, repo AutofixRepository, workRepos AutofixWorkRepos, workspaces ServiceAccounts, agents AgentFinder,
	tx app.TxRunner,
) *AutofixService {
	return &AutofixService{projects: projects, repo: repo, workRepos: workRepos, workspaces: workspaces, agents: agents, tx: tx}
}

// AutofixView は設定と、行為者が変えられるか、オンの設定の参照先の警告。
type AutofixView struct {
	Settings  project.AutofixSettings
	CanManage bool
	Warnings  []project.AutofixWarning
}

// AutofixInput は設定を変える入力。Enabled が偽なら、ほかの値は見ずにオフにする(選んでいた値は残す)。
type AutofixInput struct {
	Enabled  bool
	WorkRepo project.WorkRepositoryID
	Agent    agent.ID
	Contact  user.ID
}

// ErrAutofixAccountHidden は、オンの設定はあるが、サービスアカウントがそのプロジェクトを見られないこと(TargetFor)。
// domain.ErrNotFound と一緒に包んで返すので、errors.Is はどちらでも当たる。worker が見送りの理由を分けるのに使う。
var ErrAutofixAccountHidden = errors.New("the service account cannot see the project")

// AutofixTarget は worker が自動修正で使うもの。オンの設定と、その作業リポジトリと、run の依頼者にするサービスアカウント。
// Warnings は設定の参照先の警告で、設定の画面(Get)と同じ判定で出す。
type AutofixTarget struct {
	Settings       project.AutofixSettings
	Repo           project.WorkRepository
	ServiceAccount user.ID
	Warnings       []project.AutofixWarning
}

// Get はプロジェクトの設定を返す。行が無ければオフの既定値。見られないプロジェクトは ErrNotFound。
func (s *AutofixService) Get(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID) (AutofixView, error) {
	r, err := s.projects.resolve(ctx, actor, ws, p)
	if err != nil {
		return AutofixView{}, err
	}
	if err := r.ps.Require(access.PermProjectRead); err != nil {
		return AutofixView{}, err
	}
	settings, err := s.repo.Find(ctx, r.ps)
	if err != nil {
		return AutofixView{}, err
	}
	return s.view(ctx, r.ps, r.project, settings)
}

// Update は設定を変える。オンにするときは、作業リポジトリがこのプロジェクトのもの、エージェントがプロジェクトを見られる、
// 連絡先がプロジェクトのタスクを書ける人(サービスアカウントでない)でなければ ErrValidation、同じ GitHub のリポジトリを
// ほかのプロジェクトがオンにしていれば ErrConflict。その後でサービスアカウントを用意し、プロジェクトの人の参加者に足す。
// オフにするときは、サービスアカウントがあれば参加者から外す(無ければ作らない)。権限(PermProjectManage)は、
// ロックした後のプロジェクトで、入力の検証より先に確かめる。
// ロック順: ワークスペース(FOR SHARE)→ プロジェクト(FOR UPDATE)→ 作業リポジトリ(FOR SHARE)→ 設定の行(FOR UPDATE)
// → サービスアカウントの利用者とメンバーの行 → プロジェクトの参加者と設定の保存。
func (s *AutofixService) Update(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, in AutofixInput) (AutofixView, error) {
	var saved AutofixView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, proj, err := s.projects.lockedManage(ctx, actor, ws, p)
		if err != nil {
			return err
		}
		var next project.AutofixSettings
		var sa user.ID
		if in.Enabled {
			next, sa, err = s.enable(ctx, ps, proj, in)
		} else {
			next, sa, err = s.disable(ctx, ps)
		}
		if err != nil {
			return err
		}
		if sa != (user.ID{}) {
			if err := s.syncAccount(ctx, ps, proj, next, sa); err != nil {
				return err
			}
		}
		if err := s.repo.Save(ctx, ps, next); err != nil {
			return err
		}
		// 管理できることと、オンなら参照先が使えることは確かめ済みなので、警告は無い。
		saved = AutofixView{Settings: next, CanManage: true, Warnings: []project.AutofixWarning{}}
		return nil
	})
	if err != nil {
		return AutofixView{}, err
	}
	return saved, nil
}

// enable はオンにした設定と、用意したサービスアカウントを返す。
func (s *AutofixService) enable(ctx context.Context, ps access.ProjectScope, proj project.Project, in AutofixInput) (project.AutofixSettings, user.ID, error) {
	repo, err := s.workRepos.FindShared(ctx, ps, in.WorkRepo)
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	cur, err := s.repo.FindForUpdate(ctx, ps)
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	next, err := cur.Enable(ps, in.WorkRepo, in.Agent, in.Contact, s.projects.now())
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	refs, err := s.refs(ctx, ps, proj, next)
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	holder, err := s.repo.EnabledForRepository(ctx, workspace.ID(ps.Workspace().WorkspaceID()), repo.GitHubRepositoryID)
	switch {
	case err == nil:
		refs.RepoHolder = holder
	case !errors.Is(err, domain.ErrNotFound):
		return project.AutofixSettings{}, user.ID{}, err
	}
	if err := next.CheckRefs(refs); err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	sa, err := s.workspaces.EnsureServiceAccount(ctx, workspace.ID(ps.Workspace().WorkspaceID()))
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	return next, sa, nil
}

// disable はオフにした設定と、外すサービスアカウント(まだ無ければゼロ値)を返す。
func (s *AutofixService) disable(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, user.ID, error) {
	cur, err := s.repo.FindForUpdate(ctx, ps)
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	next, err := cur.Disable(ps)
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	sa, err := s.workspaces.ServiceAccount(ctx, workspace.ID(ps.Workspace().WorkspaceID()))
	if errors.Is(err, domain.ErrNotFound) {
		// 一度もオンにしていないワークスペースには、外すサービスアカウントが無い。
		return next, user.ID{}, nil
	}
	if err != nil {
		return project.AutofixSettings{}, user.ID{}, err
	}
	return next, sa, nil
}

// syncAccount は設定 next に合わせて、サービスアカウント sa をプロジェクトの参加者に足す・外して保存する。プロジェクトの
// 行は lockedManage が押さえている。参加者が変わらなければ保存せず、ProjectChanged も出さない。
func (s *AutofixService) syncAccount(ctx context.Context, ps access.ProjectScope, proj project.Project, next project.AutofixSettings, sa user.ID) error {
	synced, err := proj.SyncAutofixAccount(ps, next, sa)
	if err != nil {
		return err
	}
	if slices.Equal(synced.Participants, proj.Participants) {
		return nil
	}
	if err := s.projects.repo.Save(ctx, ps, synced); err != nil {
		return err
	}
	s.projects.events.Publish(ctx, app.ProjectChanged{WorkspaceID: workspace.ID(ps.Workspace().WorkspaceID()), ProjectID: synced.ID})
	return nil
}

// TargetFor はワークスペース ws で GitHub のリポジトリ githubRepo をオンにしている設定と、その作業リポジトリと、
// サービスアカウントと、設定の参照先の警告を返す。無い・アーカイブ済みのプロジェクトの設定・作業リポジトリの登録が
// 消えていれば ErrNotFound(アーカイブ済みは EnabledForRepository が除く)。警告は、サービスアカウントのスコープで
// プロジェクトを読み、設定の画面(Get)と同じ view の判定で出す(見られなければ ErrNotFound と ErrAutofixAccountHidden)。主体を持たない worker のための
// 内部用で、HTTP には出さず、権限は見ない。読んだ値を利用者に返さない。
func (s *AutofixService) TargetFor(ctx context.Context, ws workspace.ID, githubRepo int64) (AutofixTarget, error) {
	t, err := s.target(ctx, ws, githubRepo)
	if err != nil {
		return AutofixTarget{}, err
	}
	r, err := s.projects.resolve(ctx, t.ServiceAccount, ws, t.Settings.ProjectID)
	if errors.Is(err, domain.ErrNotFound) {
		return AutofixTarget{}, fmt.Errorf("%w: %w", err, ErrAutofixAccountHidden)
	}
	if err != nil {
		return AutofixTarget{}, err
	}
	v, err := s.view(ctx, r.ps, r.project, t.Settings)
	if err != nil {
		return AutofixTarget{}, err
	}
	t.Warnings = v.Warnings
	return t, nil
}

// target は TargetFor の、警告を除いたもの(DB の設定と作業リポジトリの登録とサービスアカウント)を返す。
func (s *AutofixService) target(ctx context.Context, ws workspace.ID, githubRepo int64) (AutofixTarget, error) {
	settings, err := s.repo.EnabledForRepository(ctx, ws, githubRepo)
	if err != nil {
		return AutofixTarget{}, err
	}
	repos, err := s.workRepos.ListForWorker(ctx, ws, settings.ProjectID)
	if err != nil {
		return AutofixTarget{}, err
	}
	i := slices.IndexFunc(repos, func(w project.WorkRepository) bool { return w.ID == settings.WorkRepo })
	if i < 0 {
		return AutofixTarget{}, fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	sa, err := s.workspaces.ServiceAccount(ctx, ws)
	if err != nil {
		return AutofixTarget{}, err
	}
	return AutofixTarget{Settings: settings, Repo: repos[i], ServiceAccount: sa, Warnings: []project.AutofixWarning{}}, nil
}

// AutofixSettingsFor は TargetFor の設定だけを返す(無ければ同じく ErrNotFound。警告は読まず、参照先が使えなくても設定を
// 返す)。worker の GitHub の取り込みとポーリングが、キーの無い PR を保存するかと、自動修正の依頼を積むかの判定に使う
// (appgithub.AutofixTargets を満たす。appgithub は appproject を import できないので、ドメインの型だけで返す)。DB だけを読む。
func (s *AutofixService) AutofixSettingsFor(ctx context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error) {
	t, err := s.target(ctx, ws, githubRepo)
	if err != nil {
		return project.AutofixSettings{}, err
	}
	return t.Settings, nil
}

// AutofixEnabled はワークスペース ws のプロジェクト p の設定がオンかを返す。サービスアカウントがまだ無い・プロジェクトを
// 見られないときも false。agent の appagentrun.Executor が、自動化の run を 1 手ごとに止めるかを決めるのに使う(公開の
// プロジェクトでは参加者から外してもサービスアカウントが書けるままなので、設定そのものを見る)。主体を持たない agent の
// ための内部用で、HTTP には出さず、権限は見ない。読んだ値を利用者に返さない。
func (s *AutofixService) AutofixEnabled(ctx context.Context, ws workspace.ID, p project.ID) (bool, error) {
	settings, err := s.settingsAsServiceAccount(ctx, ws, p)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return settings.IsEnabled(), nil
}

// AutofixContact はワークスペース ws のプロジェクト p の設定の連絡先を返す。設定がオフでも、サービスアカウントが
// プロジェクトを見られれば返す(設定をオフにして止めた自動化の run も人に戻すため)。連絡先がプロジェクトのタスクを書けない
// (設定の画面の警告と同じ判定)・サービスアカウントが無い・見られないときは ErrNotFound。agent の appagentrun.Executor が、
// 自動化の run を人に戻すときにメンションする人を決めるのに使う。主体を持たない agent のための内部用で、HTTP には出さず、
// 権限は見ない。読んだ値を利用者に返さない。
func (s *AutofixService) AutofixContact(ctx context.Context, ws workspace.ID, p project.ID) (user.ID, error) {
	settings, err := s.settingsAsServiceAccount(ctx, ws, p)
	if err != nil {
		return user.ID{}, err
	}
	ok, err := s.contactCanWrite(ctx, ws, p, settings.Contact)
	if err != nil {
		return user.ID{}, err
	}
	if !ok {
		return user.ID{}, fmt.Errorf("%w: autofix contact", domain.ErrNotFound)
	}
	return settings.Contact, nil
}

// settingsAsServiceAccount は、ワークスペース ws のサービスアカウントのスコープでプロジェクト p を読み、その設定を返す
// (行が無ければオフの既定値)。サービスアカウントが無い・見られなければ ErrNotFound。
func (s *AutofixService) settingsAsServiceAccount(ctx context.Context, ws workspace.ID, p project.ID) (project.AutofixSettings, error) {
	sa, err := s.workspaces.ServiceAccount(ctx, ws)
	if err != nil {
		return project.AutofixSettings{}, err
	}
	r, err := s.projects.resolve(ctx, sa, ws, p)
	if err != nil {
		return project.AutofixSettings{}, err
	}
	return s.repo.Find(ctx, r.ps)
}

// view は設定の表示を作る。警告はオンのときだけ、参照先を確かめて出す。
func (s *AutofixService) view(ctx context.Context, ps access.ProjectScope, proj project.Project, settings project.AutofixSettings) (AutofixView, error) {
	v := AutofixView{Settings: settings, CanManage: ps.Require(access.PermProjectManage) == nil, Warnings: []project.AutofixWarning{}}
	if !settings.IsEnabled() {
		return v, nil
	}
	refs, err := s.refs(ctx, ps, proj, settings)
	if err != nil {
		return AutofixView{}, err
	}
	v.Warnings = settings.Warnings(refs)
	return v, nil
}

// refs は設定のエージェントがプロジェクトを見られるかと、連絡先がプロジェクトのタスクを書ける人かを確かめる。
// RepoHolder は埋めない。
func (s *AutofixService) refs(ctx context.Context, ps access.ProjectScope, proj project.Project, settings project.AutofixSettings) (project.AutofixRefs, error) {
	ws := workspace.ID(ps.Workspace().WorkspaceID())
	agentVisible, err := s.agentVisible(ctx, ws, proj, settings.Agent)
	if err != nil {
		return project.AutofixRefs{}, err
	}
	contact, err := s.contactCanWrite(ctx, ws, proj.ID, settings.Contact)
	if err != nil {
		return project.AutofixRefs{}, err
	}
	return project.AutofixRefs{AgentVisible: agentVisible, ContactCanWrite: contact}, nil
}

// agentVisible はエージェント a がワークスペースにあり、プロジェクトを見られるかを返す。
func (s *AutofixService) agentVisible(ctx context.Context, ws workspace.ID, proj project.Project, a agent.ID) (bool, error) {
	found, err := s.agents.Find(ctx, ws, a)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return proj.VisibleTo(found.Principal(), nil), nil
}

// contactCanWrite は u がサービスアカウントでないメンバーで、プロジェクトのタスクを書ける(PermTaskWrite)かを返す。
// 見られない・メンバーでないなら false(apptask.Service.CanWrite と同じく、u の ProjectScope で確かめる)。
func (s *AutofixService) contactCanWrite(ctx context.Context, ws workspace.ID, p project.ID, u user.ID) (bool, error) {
	ps, err := s.projects.ProjectScope(ctx, u, ws, p)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ps.Require(access.PermTaskWrite) != nil {
		return false, nil
	}
	sa, err := s.projects.isServiceAccount(ctx, ps.Workspace(), project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(u)})
	if err != nil {
		return false, err
	}
	return !sa, nil
}

// AutofixAgentRemovalHook は消したエージェントを選んでいた自動修正の設定をオフにし、そのプロジェクトの参加者から
// サービスアカウントを外す。appworkspace.MemberRemovedHook を満たし、エージェントを消すのと同じトランザクションの中で
// 呼ばれる(人のメンバーを外したときは何もしない。連絡先の人が外れたことは設定の画面の警告で知らせる)。
type AutofixAgentRemovalHook struct {
	repo AutofixRepository
}

func NewAutofixAgentRemovalHook(repo AutofixRepository) AutofixAgentRemovalHook {
	return AutofixAgentRemovalHook{repo: repo}
}

func (h AutofixAgentRemovalHook) MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	if !who.Kind.IsAgent() {
		return nil
	}
	return h.repo.DisableForAgent(ctx, ws, agent.ID(who.ID))
}

// AutofixWorkRepoDeletionHook は消した作業リポジトリの登録を指す自動修正の設定をオフにし、参加者からサービスアカウントを
// 外す。WorkRepoDeletedHook を満たし、登録を消すのと同じトランザクションの中で呼ばれる(オンの行が GitHub のリポジトリを
// 持ったまま残り、別のプロジェクトでオンにできなくなるのを防ぐ)。
type AutofixWorkRepoDeletionHook struct {
	repo AutofixRepository
}

func NewAutofixWorkRepoDeletionHook(repo AutofixRepository) AutofixWorkRepoDeletionHook {
	return AutofixWorkRepoDeletionHook{repo: repo}
}

func (h AutofixWorkRepoDeletionHook) WorkRepoDeleted(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error {
	return h.repo.DisableForWorkRepository(ctx, ps, id)
}
