package appproject_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type autofixEnv struct {
	env
	autofix  *appproject.AutofixService
	repos    *projecttest.WorkRepos
	settings *projecttest.Autofix
	agents   *projecttest.AgentList
	bot      agent.Agent
	viewer   user.User
	now      time.Time
}

// newAutofixEnv は newEnv に、ワークスペースのエージェント 1 つと閲覧者 1 人を足して、自動修正の設定の Service を組む。
func newAutofixEnv(t *testing.T) autofixEnv {
	t.Helper()
	e := autofixEnv{env: newEnv(t), now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	e.agents = projecttest.NewAgentList()
	e.bot = agent.Agent{ID: agent.NewID(), WorkspaceID: e.ws}
	e.agents.Add(e.bot)
	// エージェントを参加者に足せるよう、エージェントの一覧を持つ Service に組み直す。
	e.svc = appproject.NewService(e.projects, e.workspaces, e.wsRepo, e.teams, e.agents, e.wsRepo.Tx(), e.rec)
	e.svc.SetNow(func() time.Time { return e.now })
	e.repos = projecttest.NewWorkRepos()
	e.settings = projecttest.NewAutofix(e.repos)
	e.autofix = appproject.NewAutofixService(e.svc, e.settings, e.repos, e.workspaces, e.agents, e.wsRepo.Tx())
	e.viewer = e.seedViewer(t)
	return e
}

// seedViewer は閲覧者をワークスペースに足す。
func (e *autofixEnv) seedViewer(t *testing.T) user.User {
	t.Helper()
	ctx := context.Background()
	n, _ := user.NewDisplayName("Viewer")
	v := user.User{ID: user.ID(uuid.New()), Profile: user.Profile{DisplayName: n}}
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	ws, err := e.wsRepo.Find(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: v.ID.Principal(), DisplayName: n, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	return v
}

// register はプロジェクト p に GitHub のリポジトリ githubID の作業リポジトリを登録する。
func (e *autofixEnv) register(p project.Project, githubID int64) project.WorkRepository {
	w := project.WorkRepository{ID: project.NewWorkRepositoryID(), ProjectID: p.ID, GitHubRepositoryID: githubID, FullName: "your-org/app"}
	e.repos.Add(p.WorkspaceID, w)
	return w
}

func (e *autofixEnv) enable(w project.WorkRepository, contact user.ID) appproject.AutofixInput {
	return appproject.AutofixInput{Enabled: true, WorkRepo: w.ID, Agent: e.bot.ID, Contact: contact}
}

func (e *autofixEnv) serviceAccount(t *testing.T) user.ID {
	t.Helper()
	sa, err := e.workspaces.ServiceAccount(context.Background(), e.ws)
	if err != nil {
		t.Fatal(err)
	}
	return sa
}

func hasUserParticipant(p project.Project, uid user.ID) bool {
	return slices.Contains(p.Participants, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(uid)})
}

// オンにすると、サービスアカウントを用意してプロジェクトの人の参加者に足し、オンにした時刻を記録する。
func TestAutofixUpdate_AddsServiceAccountParticipant(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPrivate)
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.member.ID)}); err != nil {
		t.Fatal(err)
	}
	// 非公開のプロジェクトでは、エージェントは参加者でなければ見えない。
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(e.register(p, 100), e.member.ID)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invisible agent err = %v, want ErrValidation", err)
	}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.bot.ID)}); err != nil {
		t.Fatal(err)
	}
	w := e.register(p, 101)
	v, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !v.Settings.IsEnabled() || v.Settings.WorkRepo != w.ID || !v.Settings.EnabledAt.Equal(e.now) || !v.CanManage || len(v.Warnings) != 0 {
		t.Errorf("view = %+v", v)
	}
	sa := e.serviceAccount(t)
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !hasUserParticipant(got.Project, sa) {
		t.Errorf("participants = %v, want the service account %v", got.Project.Participants, sa)
	}
	// 保存した設定を読める。
	read, err := e.autofix.Get(ctx, e.member.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !read.Settings.IsEnabled() || read.CanManage || len(read.Warnings) != 0 {
		t.Errorf("member view = %+v", read)
	}
}

// オフにするとサービスアカウントを参加者から外す。一度もオンにしていないプロジェクトをオフにしても失敗せず、
// サービスアカウントも作らない。
func TestAutofixUpdate_DisableRemovesParticipant(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	never := e.create(t, e.owner, "NEW", project.VisibilityPublic)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, never.ID, appproject.AutofixInput{}); err != nil {
		t.Fatalf("disable never enabled err = %v", err)
	}
	if _, err := e.workspaces.ServiceAccount(ctx, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("service account err = %v, want ErrNotFound (not created)", err)
	}

	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	sa := e.serviceAccount(t)
	v, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{})
	if err != nil {
		t.Fatal(err)
	}
	if v.Settings.IsEnabled() || v.Settings.Agent != e.bot.ID {
		t.Errorf("view = %+v, want off keeping the agent", v)
	}
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hasUserParticipant(got.Project, sa) {
		t.Errorf("participants = %v, want without the service account", got.Project.Participants)
	}
}

// 同じワークスペースで同じ GitHub のリポジトリをほかのプロジェクトがオンにしていれば ErrConflict。
func TestAutofixUpdate_ConflictWhenRepoEnabledElsewhere(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	a := e.create(t, e.owner, "AAA", project.VisibilityPublic)
	b := e.create(t, e.owner, "BBB", project.VisibilityPublic)
	wa, wb := e.register(a, 100), e.register(b, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, a.ID, e.enable(wa, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, b.ID, e.enable(wb, e.member.ID)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	// オンのまま同じプロジェクトで保存し直すのは衝突にしない。参加者は変わらないので、プロジェクトの変更の合図も出さない。
	before := len(e.rec.Events())
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, a.ID, e.enable(wa, e.owner.ID)); err != nil {
		t.Errorf("re-save err = %v", err)
	}
	if got := e.rec.Events()[before:]; len(got) != 0 {
		t.Errorf("events on re-save = %v, want none", got)
	}
}

// 連絡先はプロジェクトのタスクを書ける人に限る。サービスアカウント・閲覧者・ワークスペースの外の人は ErrValidation。
func TestAutofixUpdate_RejectsServiceAccountContact(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	sa := e.serviceAccount(t)
	for name, contact := range map[string]user.ID{"service account": sa, "viewer": e.viewer.ID, "outsider": user.ID(uuid.New())} {
		if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, contact)); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
}

// 作業リポジトリはこのプロジェクトのものに限る。ほかのプロジェクトの登録は ErrValidation(404 にしない)。
func TestAutofixUpdate_RejectsRepoOfOtherProject(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	other := e.create(t, e.owner, "OTH", project.VisibilityPublic)
	w := e.register(other, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

// 管理できない人は、入力の検証より先に ErrForbidden。サービスアカウントも作らない。
func TestAutofixUpdate_RequiresManageFirst(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	if _, err := e.autofix.Update(ctx, e.member.ID, e.ws, p.ID, appproject.AutofixInput{Enabled: true}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if _, err := e.workspaces.ServiceAccount(ctx, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("service account err = %v, want ErrNotFound", err)
	}
}

// 行が無ければオフの既定値。オンの設定の参照先が使えなくなっていれば警告を出す。
func TestAutofixGet_DefaultsAndWarnings(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	v, err := e.autofix.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Settings.IsEnabled() || v.Settings.ProjectID != p.ID || !v.CanManage || len(v.Warnings) != 0 {
		t.Errorf("default view = %+v", v)
	}
	w := e.register(p, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	e.agents.Remove(e.bot.ID)
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, p.ID, p.Name, p.Description, p.Period, p.Status, project.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	v, err = e.autofix.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []project.AutofixWarning{project.AutofixWarningAgentNotVisible, project.AutofixWarningContactCannotWrite}
	if !slices.Equal(v.Warnings, want) {
		t.Errorf("warnings = %v, want %v", v.Warnings, want)
	}
}

// worker 向けの引き当て: オンの設定を GitHub のリポジトリ ID で引き、作業リポジトリとサービスアカウントを返す。
// オフ・別のワークスペースなら ErrNotFound。
func TestAutofixTargetFor(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.TargetFor(ctx, e.ws, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("before enable err = %v, want ErrNotFound", err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	got, err := e.autofix.TargetFor(ctx, e.ws, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings.ProjectID != p.ID || got.Repo.ID != w.ID || got.ServiceAccount != e.serviceAccount(t) {
		t.Errorf("target = %+v", got)
	}
	if _, err := e.autofix.TargetFor(ctx, workspace.ID(uuid.New()), 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace err = %v, want ErrNotFound", err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.autofix.TargetFor(ctx, e.ws, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after disable err = %v, want ErrNotFound", err)
	}
}

// TargetFor の警告は Get と同じ判定で出す: 参照先が使えれば無し、エージェントが消え連絡先が書けなくなれば両方。
func TestAutofixTargetFor_Warnings(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	got, err := e.autofix.TargetFor(ctx, e.ws, 100)
	if err != nil || len(got.Warnings) != 0 {
		t.Fatalf("target = %+v, %v", got, err)
	}
	e.agents.Remove(e.bot.ID)
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, p.ID, p.Name, p.Description, p.Period, p.Status, project.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	got, err = e.autofix.TargetFor(ctx, e.ws, 100)
	if err != nil {
		t.Fatal(err)
	}
	view, err := e.autofix.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []project.AutofixWarning{project.AutofixWarningAgentNotVisible, project.AutofixWarningContactCannotWrite}
	if !slices.Equal(got.Warnings, want) || !slices.Equal(view.Warnings, got.Warnings) {
		t.Errorf("target warnings = %v, view = %v, want %v", got.Warnings, view.Warnings, want)
	}
	// 取り込みが使う AutofixSettingsFor は、警告があっても設定を返す。
	if s, err := e.autofix.AutofixSettingsFor(ctx, e.ws, 100); err != nil || !s.IsEnabled() {
		t.Errorf("settings for = %+v, %v", s, err)
	}
}

// サービスアカウントが非公開のプロジェクトの参加者から外れて見られなければ、TargetFor は ErrNotFound と
// ErrAutofixAccountHidden(見送りの理由を分ける)。設定が無いときは ErrAutofixAccountHidden にしない。
func TestAutofixTargetFor_AccountHidden(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPrivate)
	w := e.register(p, 100)
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.bot.ID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.autofix.TargetFor(ctx, e.ws, 100); errors.Is(err, appproject.ErrAutofixAccountHidden) {
		t.Errorf("before enable err = %v", err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.owner.ID)); err != nil {
		t.Fatal(err)
	}
	if err := e.projects.RemoveUserParticipant(ctx, e.ws, e.serviceAccount(t)); err != nil {
		t.Fatal(err)
	}
	_, err := e.autofix.TargetFor(ctx, e.ws, 100)
	if !errors.Is(err, domain.ErrNotFound) || !errors.Is(err, appproject.ErrAutofixAccountHidden) {
		t.Errorf("hidden err = %v", err)
	}
}

// AutofixEnabled は、プロジェクトの設定がオンのときだけ true。サービスアカウントが無い・見られないときは false。
func TestAutofixEnabled(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPrivate)
	w := e.register(p, 100)
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.bot.ID)}); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.autofix.AutofixEnabled(ctx, e.ws, p.ID); err != nil || ok {
		t.Errorf("before the service account exists = %v, %v", ok, err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.owner.ID)); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.autofix.AutofixEnabled(ctx, e.ws, p.ID); err != nil || !ok {
		t.Errorf("enabled = %v, %v", ok, err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{}); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.autofix.AutofixEnabled(ctx, e.ws, p.ID); err != nil || ok {
		t.Errorf("after disable = %v, %v", ok, err)
	}
}

// AutofixContact は、連絡先がプロジェクトのタスクを書けるときだけ返す。書けなくなったら ErrNotFound(メンションせずに
// 人に戻す)。設定のオン・オフは見ない(人に戻すかは Executor が設定と run の終わり方で決める)ので、オフにした後も、
// サービスアカウントが見られれば連絡先を返す。
func TestAutofixContact(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.AutofixContact(ctx, e.ws, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("before enable err = %v, want ErrNotFound", err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	if got, err := e.autofix.AutofixContact(ctx, e.ws, p.ID); err != nil || got != e.member.ID {
		t.Errorf("contact = %v, %v, want %v", got, err, e.member.ID)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.autofix.AutofixContact(ctx, e.ws, p.ID); err != nil || got != e.member.ID {
		t.Errorf("after disable contact = %v, %v, want %v", got, err, e.member.ID)
	}
	// オンに戻して非公開にすると、サービスアカウントは参加者として見られるが、参加者でない連絡先はタスクを書けない。
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, p.ID, p.Name, p.Description, p.Period, p.Status, project.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	if _, err := e.autofix.AutofixContact(ctx, e.ws, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("contact cannot write err = %v, want ErrNotFound", err)
	}
}

// サービスアカウントの参加は設定だけで変わる。手での追加・外す・オーナーの移譲は ErrForbidden で、設定のオン・オフは
// 今どおり通る。
func TestManualParticipantChange_RefusesServiceAccount(t *testing.T) {
	e := newAutofixEnv(t)
	ctx := context.Background()
	p := e.create(t, e.owner, "APP", project.VisibilityPublic)
	w := e.register(p, 100)
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	sa := e.serviceAccount(t)
	saPart := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(sa)}
	if err := e.svc.RemoveParticipant(ctx, e.owner.ID, e.ws, p.ID, saPart); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("remove err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.TransferOwner(ctx, e.owner.ID, e.ws, p.ID, sa); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("transfer err = %v, want ErrForbidden", err)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{}); err != nil {
		t.Fatalf("disable err = %v", err)
	}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, saPart); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("add err = %v, want ErrForbidden", err)
	}
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hasUserParticipant(got.Project, sa) || got.Project.Owner != e.owner.ID {
		t.Errorf("project = %+v, want unchanged by the manual operations", got.Project)
	}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, p.ID, e.enable(w, e.member.ID)); err != nil {
		t.Errorf("enable again err = %v", err)
	}
	// 人の参加者は今どおり手で変えられる。
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.member.ID)}); err != nil {
		t.Errorf("add a person err = %v", err)
	}
}
