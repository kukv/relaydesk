package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// taskEnv は実 DB と実 Service で組んだルータと、次の利用者・プロジェクト・タスクを持つ。トークンは利用者の subject と同じ。
//
// ワークスペース A のメンバー: owner(member。pub と priv のオーナー)、adminNP(admin。priv に参加していない)、
// memberNP(member。priv に参加していない)、viewer(Viewer)。ワークスペース B のメンバーは adminB と memberNP(member)。
// pub は公開、priv は非公開(参加者はオーナーだけ)。pubTask と privTask はそれぞれのタスク。
// B には公開プロジェクト pubB と、そのステータス・ラベル・マイルストーン・タスク・チームがある(別のワークスペースの参照)。
// unused は A の共通のプロジェクトの定義で、pub で選択していない。clock は受信箱の今の時刻(書き換えると進む)。
// storage は添付の中身を置くフェイクのストレージ。
type taskEnv struct {
	router            http.Handler
	wsA, wsB          workspace.ID
	pub, priv         project.Project
	pubTask, privTask task.Task
	adminB, memberNP  user.User
	viewer            user.User
	owner             user.User
	foreignStatus     status.ID
	foreignLabel      label.ID
	foreignMilestone  project.MilestoneID
	foreignTask       task.Task
	foreignTeam       team.ID
	unused            property.ID
	clock             *time.Time
	storage           *attachmenttest.Storage
	// comments と tx は、ルールのコメントを API を通さずに書くためのもの。
	comments *appcomment.Service
	tx       db.Tx
	// runs と coder は、エージェントの run を API を通さずに足すためのもの。coder は A のエージェント(キーは持つ)。
	runs  *db.AgentRunRepository
	coder agent.Agent
	// ruleRepo は実行の記録を API を通さずに足すためのもの。
	ruleRepo *db.RuleRepository
	// gh・ingestor・githubAPI・githubBox は GitHub 連携(有効)のもの。App とインストールは bindGitHub で置き、置いた
	// App を githubApp に入れる。
	gh        *db.GitHubRepository
	ingestor  *appgithub.Ingestor
	githubAPI *githubtest.API
	githubBox *secretbox.Box
	githubApp *github.App
	// projects と workRepos は、作業するリポジトリを API を通さずに登録するためのもの(addWorkRepo)。
	projects  *appproject.Service
	workRepos *db.WorkRepoRepository
	// gdb・users・tasks・deps は、同じ DB と Service で別のルータ(MCP の口つき)を組むためのもの。
	gdb   *gorm.DB
	users *appuser.Service
	tasks *apptask.Service
	deps  HandlerDeps
}

func newTaskEnv(t *testing.T) taskEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	ruleRepo := db.NewRuleRepository(gdb)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)},
		[]appworkspace.MemberRemovedHook{
			appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
			appnotification.NewMemberRemovalHook(db.NewNotificationRepository(gdb)),
		}, time.Now, &apptest.Recorder{})
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(taskRepo)})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, db.NewAgentRepository(gdb), tx, &apptest.Recorder{})
	statuses := appstatus.NewService(statusRepo, workspaces, wsRepo, tx)
	labels := applabel.NewService(labelRepo, workspaces, wsRepo, tx)
	properties := appproperty.NewService(propertyRepo, workspaces, wsRepo, projects, projectRepo, tx, &apptest.Recorder{})
	rules := apprule.NewService(apprule.Deps{
		Repo: ruleRepo, Scopes: workspaces, Locks: wsRepo, Projects: projects, ProjectRows: projectRepo, Statuses: statusRepo, Labels: labelRepo,
		Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Tx: tx,
	})
	notificationRepo := db.NewNotificationRepository(gdb)
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
	})
	storage := attachmenttest.NewStorage()
	attachments := appattachment.NewService(appattachment.Deps{
		Repo: db.NewAttachmentRepository(gdb), Storage: storage, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: &apptest.Recorder{}, Now: time.Now,
	})
	// Issue の取り込みは GitHub の Service で Issue を読む(GitHub の Service を作った後で入れる)。
	workRepos := db.NewWorkRepoRepository(gdb)
	issues := &issueReader{}
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: &apptest.Recorder{},
		Notifier: notifier, Attachments: attachments, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
		WorkRepos: workRepos, Issues: issues,
	})

	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: &apptest.Recorder{}, Now: time.Now,
		Notifier: notifier, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})
	// 受信箱の今の時刻は clock で動かす(スヌーズの期限を過ぎた後を確かめるため)。DB に入れても丸まらないよう秒で切る。
	clock := time.Now().Truncate(time.Second)
	notifications := appnotification.NewService(appnotification.Deps{
		Repo: notificationRepo, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: &apptest.Recorder{}, Now: func() time.Time { return clock },
	})

	u := map[string]user.User{}
	for _, sub := range []string{"owner", "adminNP", "memberNP", "viewer", "adminB"} {
		u[sub] = dbUser(t, userRepo, sub, sub == "adminNP" || sub == "adminB")
	}
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, u["adminNP"].ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for sub, role := range map[string]access.WorkspaceRole{"owner": access.RoleMember, "memberNP": access.RoleMember, "viewer": access.RoleViewer} {
		if wsA, err = wsA.AddMember(workspace.Member{Principal: u[sub].ID.Principal(), DisplayName: u[sub].Profile.DisplayName, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	n, _ = workspace.NewName("B")
	wsB, err := workspaces.Create(ctx, u["adminB"].ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if wsB, err = wsB.AddMember(workspace.Member{Principal: u["memberNP"].ID.Principal(), DisplayName: u["memberNP"].Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, wsB); err != nil {
		t.Fatal(err)
	}
	e := taskEnv{
		wsA: wsA.ID, wsB: wsB.ID, owner: u["owner"], adminB: u["adminB"], memberNP: u["memberNP"], viewer: u["viewer"], clock: &clock, storage: storage,
		comments: comments, tx: tx, ruleRepo: ruleRepo, projects: projects, workRepos: workRepos,
	}

	newProject := func(actor user.ID, ws workspace.ID, key string, vis project.Visibility) project.Project {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, actor, ws, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	newTask := func(actor user.ID, ws workspace.ID, p project.Project, raw string) task.Task {
		title, _ := task.NewTitle(raw)
		v, err := tasks.Create(ctx, actor, ws, p.ID, apptask.NewTask{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return v.Task
	}
	e.pub = newProject(u["owner"].ID, e.wsA, "PUB", project.VisibilityPublic)
	e.priv = newProject(u["owner"].ID, e.wsA, "PRIV", project.VisibilityPrivate)
	e.pubTask = newTask(u["owner"].ID, e.wsA, e.pub, "公開のタスク")
	e.privTask = newTask(u["owner"].ID, e.wsA, e.priv, "非公開のタスク")

	pubB := newProject(e.adminB.ID, e.wsB, "PUBB", project.VisibilityPublic)
	e.foreignTask = newTask(e.adminB.ID, e.wsB, pubB, "B のタスク")
	sts, err := statuses.List(ctx, e.adminB.ID, e.wsB)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignStatus = sts[1].ID
	ln, _ := label.NewName("B")
	c, _ := color.New("#123456")
	l, err := labels.Create(ctx, e.adminB.ID, e.wsB, ln, c)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignLabel = l.ID
	mn, _ := project.NewName("B")
	m, err := projects.CreateMilestone(ctx, e.adminB.ID, e.wsB, pubB.ID, mn, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	e.foreignMilestone = m.ID
	tn, _ := team.NewName("B")
	tm, err := teams.Create(ctx, e.adminB.ID, e.wsB, tn)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignTeam = tm.ID
	pn, _ := property.NewName("未使用")
	d, err := properties.CreateShared(ctx, u["adminNP"].ID, e.wsA, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.unused = d.ID

	e.gh = db.NewGitHubRepository(gdb)
	e.githubAPI = &githubtest.API{}
	if e.githubBox, err = secretbox.New(bytes.Repeat([]byte{5}, 32)); err != nil {
		t.Fatal(err)
	}
	e.githubApp = &github.App{}
	githubService := appgithub.NewService(appgithub.Deps{
		Repo: e.gh, Apps: &githubtest.Apps{API: e.githubAPI}, Sealer: e.githubBox, Scopes: workspaces, Projects: projects, Tasks: tasks, Tx: tx,
		Events: &apptest.Recorder{}, Config: appgithub.Settings{WebURL: githubWebURL}, Now: time.Now,
	})
	issues.svc = githubService
	e.ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
		Repo: e.gh, Apps: githubService, Tx: tx, Events: &apptest.Recorder{}, Tasks: tasks, Scopes: projects, Locks: wsRepo, Now: time.Now,
		WebURL:   githubWebURL,
		Autofix:  appproject.NewAutofixService(projects, db.NewAutofixRepository(gdb), e.workRepos, workspaces, db.NewAgentRepository(gdb), tx),
		KeyLinks: appproject.NewWorkRepoService(projects, e.workRepos, githubService, tx),
	})

	e.runs = db.NewAgentRunRepository(gdb)
	agentService := appagent.NewService(appagent.Deps{
		Agents: db.NewAgentRepository(gdb), Workspaces: wsRepo, Scoper: workspaces, Enabled: true, Tx: tx,
		Runs: e.runs, Events: &apptest.Recorder{}, Now: time.Now,
	})
	if e.coder, err = agentService.Create(ctx, u["adminNP"].ID, e.wsA, appagent.CreateInput{Name: "coder", DisplayName: "Coder"}); err != nil {
		t.Fatal(err)
	}
	agentRuns := appagentrun.NewService(appagentrun.ServiceDeps{
		Repo: e.runs, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Subtasks: tasks, Comments: comments, Tx: tx,
		Events: &apptest.Recorder{}, Now: time.Now, Agents: db.NewAgentRepository(gdb), ReviewerApps: githubService, Locks: wsRepo,
	})

	e.gdb, e.users, e.tasks = gdb, users, tasks
	e.deps = HandlerDeps{Agents: agentService, AgentRuns: agentRuns, Users: users, Admins: users, Workspaces: workspaces, Teams: teams, Statuses: statuses, Labels: labels, Projects: projects, Properties: properties, Tasks: tasks, Comments: comments, Notifications: notifications, Attachments: attachments, Search: appsearch.NewService(db.NewSearchRepository(gdb), workspaces), Rules: rules, GitHub: githubService}
	e.router = NewRouter(RouterDeps{
		API:  NewHandler(e.deps),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

type apiTask struct {
	ID        string  `json:"id"`
	Key       string  `json:"key"`
	Title     string  `json:"title"`
	StatusID  string  `json:"statusId"`
	StartDate *string `json:"startDate"`
	DueDate   *string `json:"dueDate"`
	UpdatedAt string  `json:"updatedAt"`
}

func tasksBase(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/tasks"
}

func taskPath(ws workspace.ID, id task.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/tasks/" + id.String()
}

func decodeTask(t *testing.T, w *httptest.ResponseRecorder) apiTask {
	t.Helper()
	var v apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

func errorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Message
}

// taskRequests はタスク 1 件に対する 6 経路を、本文を正しい形にして並べる。
func taskRequests(ws workspace.ID, p project.ID, id task.ID) []projectReq {
	tp := taskPath(ws, id)
	return []projectReq{
		{http.MethodGet, tasksBase(ws, p), ""},
		{http.MethodPost, tasksBase(ws, p), `{"title":"x"}`},
		{http.MethodGet, tp, ""},
		{http.MethodPatch, tp, `{"title":"x"}`},
		{http.MethodDelete, tp, ""},
		{http.MethodGet, tp + "/activities", ""},
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)には、一覧・作成・取得・更新・削除・履歴の
// 6 経路すべてが、存在しないプロジェクト・タスクと同じ 404 になる。何も変わらない。
func TestTaskAPI_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	hidden := taskRequests(e.wsA, e.priv.ID, e.privTask.ID)
	unknown := taskRequests(e.wsA, project.NewID(), task.NewID())
	for _, who := range []string{"adminNP", "memberNP"} {
		for i, r := range hidden {
			w := request(e.router, r.method, r.path, who, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", who, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			if wu := request(e.router, u.method, u.path, who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: hidden %d %s vs unknown %d %s", who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	w := request(e.router, http.MethodGet, tasksBase(e.wsA, e.priv.ID), "owner", "")
	var list []apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Title != "非公開のタスク" {
		t.Errorf("tasks after: %d %s", w.Code, w.Body.String())
	}
}

// 別のワークスペースのタスクの ID は、どの経路でも存在しないタスクと同じ 404 になる(B のメンバーから A のタスク、
// A のメンバーから B のタスク)。
func TestTaskAPI_OtherWorkspaceGets404(t *testing.T) {
	e := newTaskEnv(t)
	byID := func(ws workspace.ID, id task.ID) []projectReq {
		return taskRequests(ws, project.NewID(), id)[2:]
	}
	for _, c := range []struct {
		who     string
		ws      workspace.ID
		foreign task.ID
	}{
		{"owner", e.wsA, e.foreignTask.ID},
		{"adminB", e.wsB, e.pubTask.ID},
		{"adminB", e.wsA, e.pubTask.ID},
	} {
		unknown := byID(c.ws, task.NewID())
		for i, r := range byID(c.ws, c.foreign) {
			w := request(e.router, r.method, r.path, c.who, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", c.who, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			if wu := request(e.router, u.method, u.path, c.who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: foreign %d %s vs unknown %d %s", c.who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	if w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusOK || decodeTask(t, w).Title != "公開のタスク" {
		t.Errorf("task after: %d %s", w.Code, w.Body.String())
	}
}

// PATCH の本文で、別のワークスペースのもの・見えないもの・使っていないものを指定すると、すべて 400 で、
// message が存在しない ID のときと同じになる。タスクは変わらない。
func TestTaskAPI_ForeignReferencesAreValidation(t *testing.T) {
	e := newTaskEnv(t)
	tp := taskPath(e.wsA, e.pubTask.ID)
	before := request(e.router, http.MethodGet, tp, "memberNP", "").Body.String()
	random := uuid.NewString()
	cases := []struct {
		name, foreign, unknown string
	}{
		{"status", `{"statusId":"` + uuid.UUID(e.foreignStatus).String() + `"}`, `{"statusId":"` + random + `"}`},
		{"label", `{"labelIds":["` + e.foreignLabel.String() + `"]}`, `{"labelIds":["` + random + `"]}`},
		{"milestone", `{"milestoneId":"` + e.foreignMilestone.String() + `"}`, `{"milestoneId":"` + random + `"}`},
		{"parent in another workspace", `{"parentId":"` + e.foreignTask.ID.String() + `"}`, `{"parentId":"` + random + `"}`},
		{"parent in a hidden project", `{"parentId":"` + e.privTask.ID.String() + `"}`, `{"parentId":"` + random + `"}`},
		{"team assignee", `{"assignees":[{"kind":"team","id":"` + e.foreignTeam.String() + `"}]}`, `{"assignees":[{"kind":"team","id":"` + random + `"}]}`},
		{"user of another workspace", `{"assignees":[{"kind":"user","id":"` + uuid.UUID(e.adminB.ID).String() + `"}]}`, `{"assignees":[{"kind":"user","id":"` + random + `"}]}`},
		{"unused property", `{"properties":[{"propertyId":"` + e.unused.String() + `","value":"x"}]}`, `{"properties":[{"propertyId":"` + random + `","value":"x"}]}`},
	}
	for _, c := range cases {
		w := request(e.router, http.MethodPatch, tp, "memberNP", c.foreign)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400", c.name, w.Code, w.Body.String())
			continue
		}
		wu := request(e.router, http.MethodPatch, tp, "memberNP", c.unknown)
		if wu.Code != http.StatusBadRequest || errorMessage(t, wu) != errorMessage(t, w) {
			t.Errorf("%s: foreign %q vs unknown %d %s", c.name, errorMessage(t, w), wu.Code, wu.Body.String())
		}
	}
	if after := request(e.router, http.MethodGet, tp, "memberNP", "").Body.String(); after != before {
		t.Errorf("task changed:\nbefore %s\nafter  %s", before, after)
	}
}

// {"dueDate": null} は期限だけを消し(開始日は残る)、{} は何も変えない。
func TestTaskAPI_PatchNullClears(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"期限つき","startDate":"2026-12-01","dueDate":"2026-12-24"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	created := decodeTask(t, w)
	if created.Key != "PUB-2" || created.DueDate == nil || *created.DueDate != "2026-12-24" {
		t.Fatalf("created = %+v", created)
	}
	id, _ := task.ParseID(created.ID)
	tp := taskPath(e.wsA, id)

	w = request(e.router, http.MethodPatch, tp, "owner", `{"dueDate":null}`)
	got := decodeTask(t, w)
	if w.Code != http.StatusOK || got.DueDate != nil || got.StartDate == nil || *got.StartDate != "2026-12-01" {
		t.Fatalf("after null: %d %s", w.Code, w.Body.String())
	}

	before := request(e.router, http.MethodGet, tp, "owner", "").Body.String()
	if w := request(e.router, http.MethodPatch, tp, "owner", `{}`); w.Code != http.StatusOK || w.Body.String() != before {
		t.Errorf("empty patch changed the task:\nbefore %s\nafter  %d %s", before, w.Code, w.Body.String())
	}

	w = request(e.router, http.MethodGet, tp+"/activities", "owner", "")
	var acts []struct {
		Kind    string `json:"kind"`
		Changes []struct {
			Field string          `json:"field"`
			From  json.RawMessage `json:"from"`
			To    json.RawMessage `json:"to"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &acts); err != nil || len(acts) != 2 {
		t.Fatalf("activities: %d %s", w.Code, w.Body.String())
	}
	if c := acts[1].Changes; acts[1].Kind != "updated" || len(c) != 1 || c[0].Field != "due_date" || string(c[0].From) != `"2026-12-24"` || string(c[0].To) != "null" {
		t.Errorf("activities = %s", w.Body.String())
	}
}

// ワークスペースの Viewer は公開プロジェクトのタスクを読めるが、変えられない。
func TestTaskAPI_ViewerForbidden(t *testing.T) {
	e := newTaskEnv(t)
	tp := taskPath(e.wsA, e.pubTask.ID)
	if w := request(e.router, http.MethodPatch, tp, "viewer", `{"title":"x"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("patch: got %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, tp, "viewer", ""); w.Code != http.StatusOK {
		t.Errorf("get: got %d %s, want 200", w.Code, w.Body.String())
	}
}

// 子タスクを持つタスクは削除できない(409)。子を消せば消せる。
func TestTaskAPI_DeleteWithChildren(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"子","parentId":"`+e.pubTask.ID.String()+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create child: %d %s", w.Code, w.Body.String())
	}
	child, _ := task.ParseID(decodeTask(t, w).ID)
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("delete parent: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, child), "owner", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete child: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete parent after the child: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusNotFound {
		t.Errorf("get deleted: %d %s", w.Code, w.Body.String())
	}
}

func myTasksPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/my-tasks"
}

func byKeyPath(ws workspace.ID, key string) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/tasks/by-key/" + key
}

// mustStatus は w のステータスが want でなければテストを止める。
func mustStatus(t *testing.T, w *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("%s: got %d %s, want %d", what, w.Code, w.Body.String(), want)
	}
}

// myTaskKeys はマイタスクのキーを順に返す。
func myTaskKeys(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var list []apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	keys := make([]string, 0, len(list))
	for _, v := range list {
		keys = append(keys, v.Key)
	}
	return keys
}

// マイタスクは、本人かそのチームが担当のタスクのうち、見られるプロジェクトのものだけを返す。非公開プロジェクトの
// 参加者から外れると、担当のままでもそのタスクは出ない。別のワークスペースの担当は出ない。各要素は ID で引いたときと
// 本文を除いて同じ形。
func TestMyTasks_ExcludesHiddenProjects(t *testing.T) {
	e := newTaskEnv(t)
	me := uuid.UUID(e.memberNP.ID).String()
	privParticipant := projectPath(e.wsA, e.priv.ID) + "/participants/user/" + me
	assignTo := func(ws workspace.ID, id task.ID, who, kind, assignee string) {
		t.Helper()
		w := request(e.router, http.MethodPatch, taskPath(ws, id), who, `{"assignees":[{"kind":"`+kind+`","id":"`+assignee+`"}]}`)
		mustStatus(t, w, http.StatusOK, "assign "+id.String())
	}

	mustStatus(t, request(e.router, http.MethodPut, privParticipant, "owner", ""), http.StatusOK, "add participant")
	assignTo(e.wsA, e.privTask.ID, "owner", "user", me)
	w := request(e.router, http.MethodGet, myTasksPath(e.wsA), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks as a participant")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PRIV-1"}) {
		t.Fatalf("my tasks as a participant = %v", got)
	}

	w = request(e.router, http.MethodPost, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/teams", "adminNP", `{"name":"開発"}`)
	mustStatus(t, w, http.StatusCreated, "create team")
	var tm struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tm); err != nil {
		t.Fatal(err)
	}
	w = request(e.router, http.MethodPut, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/teams/"+tm.ID+"/members/"+me, "adminNP", `{"role":"member"}`)
	mustStatus(t, w, http.StatusOK, "add team member")
	w = request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"チームの担当"}`)
	mustStatus(t, w, http.StatusCreated, "create team task")
	teamTask, _ := task.ParseID(decodeTask(t, w).ID)
	assignTo(e.wsA, teamTask, "owner", "team", tm.ID)
	assignTo(e.wsB, e.foreignTask.ID, "adminB", "user", me)

	mustStatus(t, request(e.router, http.MethodDelete, privParticipant, "owner", ""), http.StatusNoContent, "remove participant")

	w = request(e.router, http.MethodGet, myTasksPath(e.wsA), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks in A")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PUB-2"}) {
		t.Errorf("my tasks in A = %v, want [PUB-2]", got)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("my tasks in A: %s", w.Body.String())
	}
	byID := request(e.router, http.MethodGet, taskPath(e.wsA, teamTask), "memberNP", "")
	var mine, got map[string]any
	if err := json.Unmarshal(list[0], &mine); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(byID.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "body")
	if !reflect.DeepEqual(mine, got) {
		t.Errorf("my task differs from GET by id:\nmy-tasks %s\nby id    %s", list[0], byID.Body.String())
	}

	w = request(e.router, http.MethodGet, myTasksPath(e.wsB), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks in B")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PUBB-1"}) {
		t.Errorf("my tasks in B = %v, want [PUBB-1]", got)
	}
	if w := request(e.router, http.MethodGet, myTasksPath(e.wsA), "adminB", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Errorf("non-member: got %d %s, want 404", w.Code, w.Body.String())
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)がそのキーを引くと、存在しないキー
// (番号が無い・プロジェクトのキーが無い)と同じ 404 になる。見られる人には ID で引いたときと同じタスクを返す。
func TestByKey_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	for _, c := range []struct{ who, key string }{{"owner", "PRIV-1"}, {"memberNP", "PUB-1"}, {"viewer", "PUB-1"}} {
		id := e.pubTask.ID
		if c.key == "PRIV-1" {
			id = e.privTask.ID
		}
		w := request(e.router, http.MethodGet, byKeyPath(e.wsA, c.key), c.who, "")
		mustStatus(t, w, http.StatusOK, c.who+" "+c.key)
		if byID := request(e.router, http.MethodGet, taskPath(e.wsA, id), c.who, ""); byID.Body.String() != w.Body.String() {
			t.Errorf("%s %s: by key %s vs by id %s", c.who, c.key, w.Body.String(), byID.Body.String())
		}
	}
	for _, who := range []string{"adminNP", "memberNP"} {
		w := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PRIV-1"), who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s PRIV-1: got %d %s, want 404", who, w.Code, w.Body.String())
		}
		for _, unknown := range []string{"PRIV-99", "PUB-99", "NOPE-1"} {
			if wu := request(e.router, http.MethodGet, byKeyPath(e.wsA, unknown), who, ""); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s: hidden %d %s vs %s %d %s", who, w.Code, w.Body.String(), unknown, wu.Code, wu.Body.String())
			}
		}
	}
}

// ワークスペースのメンバーでない人がキーを引く・別のワークスペースのプロジェクトのキーを引くと、存在しないキーと
// 同じ 404 になる。
func TestByKey_NonMember(t *testing.T) {
	e := newTaskEnv(t)
	for _, c := range []struct {
		who string
		ws  workspace.ID
		key string
	}{
		{"adminB", e.wsA, "PUB-1"},
		{"owner", e.wsA, "PUBB-1"},
		{"owner", e.wsB, "PUBB-1"},
	} {
		w := request(e.router, http.MethodGet, byKeyPath(c.ws, c.key), c.who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404", c.who, c.key, w.Code, w.Body.String())
		}
		if wu := request(e.router, http.MethodGet, byKeyPath(c.ws, "NOPE-1"), c.who, ""); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s %s: %d %s vs unknown %d %s", c.who, c.key, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	if w := request(e.router, http.MethodGet, byKeyPath(e.wsB, "PUBB-1"), "adminB", ""); w.Code != http.StatusOK || decodeTask(t, w).Title != "B のタスク" {
		t.Errorf("adminB PUBB-1: %d %s", w.Code, w.Body.String())
	}
}

// 形の正しくないキーは 400。
func TestByKey_Malformed(t *testing.T) {
	e := newTaskEnv(t)
	for _, key := range []string{"tm-1", "PUB-01", "PUB1"} {
		if w := request(e.router, http.MethodGet, byKeyPath(e.wsA, key), "owner", ""); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400", key, w.Code, w.Body.String())
		}
	}
}

type apiRelation struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Direction string `json:"direction"`
	TaskID    string `json:"taskId"`
}

type apiActivity struct {
	Kind          string  `json:"kind"`
	RelatedTaskID *string `json:"relatedTaskId"`
	Changes       []struct {
		Field    string
		From, To json.RawMessage
	} `json:"changes"`
}

func relationsPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/relations"
}

func decodeRelations(t *testing.T, w *httptest.ResponseRecorder) []apiRelation {
	t.Helper()
	mustStatus(t, w, http.StatusOK, "list relations")
	var list []apiRelation
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return list
}

func decodeActivities(t *testing.T, w *httptest.ResponseRecorder) []apiActivity {
	t.Helper()
	mustStatus(t, w, http.StatusOK, "list activities")
	var list []apiActivity
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return list
}

// relationEntries は履歴のうち、関連の追加・削除の行を「種類:相手の ID」で返す。
func relationEntries(acts []apiActivity) []string {
	out := []string{}
	for _, a := range acts {
		if a.RelatedTaskID != nil {
			out = append(out, a.Kind+":"+*a.RelatedTaskID)
		}
	}
	return out
}

func relationBody(target task.ID, kind string) string {
	return `{"targetTaskId":"` + target.String() + `","kind":"` + kind + `"}`
}

// duplicateStatus はワークスペースの重複扱いのステータスの ID を返す。
func (e taskEnv) duplicateStatus(t *testing.T) string {
	t.Helper()
	w := request(e.router, http.MethodGet, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/statuses", "owner", "")
	mustStatus(t, w, http.StatusOK, "list statuses")
	var sts []struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sts); err != nil {
		t.Fatal(err)
	}
	for _, s := range sts {
		if s.Duplicate {
			return s.ID
		}
	}
	t.Fatal("no duplicate status")
	return ""
}

// 関連の相手(POST の targetTaskId と PATCH の duplicateOf)に、見えない非公開プロジェクトのタスク・別のワークスペースの
// タスクを指定すると、存在しない ID と同じ 400 になる。関連は作られない。
func TestRelationAPI_HiddenTarget(t *testing.T) {
	e := newTaskEnv(t)
	rp := relationsPath(e.wsA, e.pubTask.ID)
	dup := e.duplicateStatus(t)
	unknown := task.NewID()
	for _, c := range []struct {
		name, path, method string
		body               func(task.ID) string
	}{
		{"post", rp, http.MethodPost, func(id task.ID) string { return relationBody(id, "blocks") }},
		{"duplicateOf", taskPath(e.wsA, e.pubTask.ID), http.MethodPatch, func(id task.ID) string {
			return `{"statusId":"` + dup + `","duplicateOf":"` + id.String() + `"}`
		}},
	} {
		wu := request(e.router, c.method, c.path, "memberNP", c.body(unknown))
		if wu.Code != http.StatusBadRequest || !strings.HasSuffix(errorMessage(t, wu), "unknown task") {
			t.Fatalf("%s unknown: got %d %s, want 400 unknown task", c.name, wu.Code, wu.Body.String())
		}
		for _, target := range []task.ID{e.privTask.ID, e.foreignTask.ID} {
			w := request(e.router, c.method, c.path, "memberNP", c.body(target))
			if w.Code != wu.Code || w.Body.String() != wu.Body.String() {
				t.Errorf("%s %s: got %d %s, want the same as unknown %s", c.name, target, w.Code, w.Body.String(), wu.Body.String())
			}
		}
	}
	if got := decodeRelations(t, request(e.router, http.MethodGet, rp, "owner", "")); len(got) != 0 {
		t.Errorf("relations after = %+v", got)
	}
	if got := decodeTask(t, request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "owner", "")); got.StatusID == dup {
		t.Errorf("status changed to duplicate")
	}
}

// 公開のタスク T と非公開のタスク U の関連を U の参加者が作ると、両方のタスクの履歴に relation_added が残る。
// 参加者でない人の T の関連と履歴には U が出ず(関連も relation_added の行も)、その関連は外せない(404)。
// 同じ組・同じ種類の二重登録は 409、自分自身は 400。外すと両方の履歴に relation_removed が残る。
func TestRelationAPI_ListHidesInvisible(t *testing.T) {
	e := newTaskEnv(t)
	tID, uID := e.pubTask.ID, e.privTask.ID
	w := request(e.router, http.MethodPost, relationsPath(e.wsA, tID), "owner", relationBody(uID, "blocks"))
	mustStatus(t, w, http.StatusCreated, "create relation")
	var rel apiRelation
	if err := json.Unmarshal(w.Body.Bytes(), &rel); err != nil {
		t.Fatal(err)
	}
	if rel.Kind != "blocks" || rel.Direction != "outgoing" || rel.TaskID != uID.String() {
		t.Fatalf("created = %+v", rel)
	}
	if strings.Contains(w.Body.String(), "PRIV-1") || strings.Contains(w.Body.String(), "非公開のタスク") {
		t.Errorf("relation leaks the key or the title: %s", w.Body.String())
	}
	if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, uID), "owner", "")); len(got) != 1 ||
		got[0].ID != rel.ID || got[0].Direction != "incoming" || got[0].TaskID != tID.String() {
		t.Errorf("U relations = %+v", got)
	}
	for _, c := range []struct{ id, other task.ID }{{tID, uID}, {uID, tID}} {
		got := relationEntries(decodeActivities(t, request(e.router, http.MethodGet, taskPath(e.wsA, c.id)+"/activities", "owner", "")))
		if !slices.Equal(got, []string{"relation_added:" + c.other.String()}) {
			t.Errorf("owner activities of %s = %v", c.id, got)
		}
	}

	for _, who := range []string{"adminNP", "memberNP"} {
		if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, tID), who, "")); len(got) != 0 {
			t.Errorf("%s T relations = %+v", who, got)
		}
		w := request(e.router, http.MethodGet, taskPath(e.wsA, tID)+"/activities", who, "")
		if got := relationEntries(decodeActivities(t, w)); len(got) != 0 || strings.Contains(w.Body.String(), uID.String()) {
			t.Errorf("%s T activities = %s", who, w.Body.String())
		}
		w = request(e.router, http.MethodDelete, relationsPath(e.wsA, tID)+"/"+rel.ID, who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s delete: got %d %s, want 404", who, w.Code, w.Body.String())
		}
	}

	if w := request(e.router, http.MethodPost, relationsPath(e.wsA, tID), "owner", relationBody(uID, "blocks")); w.Code != http.StatusConflict {
		t.Errorf("duplicate relation: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, relationsPath(e.wsA, tID), "owner", relationBody(tID, "related")); w.Code != http.StatusBadRequest {
		t.Errorf("self relation: got %d %s, want 400", w.Code, w.Body.String())
	}

	mustStatus(t, request(e.router, http.MethodDelete, relationsPath(e.wsA, tID)+"/"+rel.ID, "owner", ""), http.StatusNoContent, "delete relation")
	if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, uID), "owner", "")); len(got) != 0 {
		t.Errorf("U relations after delete = %+v", got)
	}
	for _, c := range []struct{ id, other task.ID }{{tID, uID}, {uID, tID}} {
		got := relationEntries(decodeActivities(t, request(e.router, http.MethodGet, taskPath(e.wsA, c.id)+"/activities", "owner", "")))
		if !slices.Equal(got, []string{"relation_added:" + c.other.String(), "relation_removed:" + c.other.String()}) {
			t.Errorf("owner activities of %s after delete = %v", c.id, got)
		}
	}
}

// 重複扱いのステータスへの変更は duplicateOf が要る(無ければ 400)。付ければ 200 で、重複元への duplicate の関連ができる。
func TestRelationAPI_Duplicate(t *testing.T) {
	e := newTaskEnv(t)
	dup := e.duplicateStatus(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"重複"}`)
	mustStatus(t, w, http.StatusCreated, "create task")
	id, _ := task.ParseID(decodeTask(t, w).ID)
	tp := taskPath(e.wsA, id)

	if w := request(e.router, http.MethodPatch, tp, "memberNP", `{"statusId":"`+dup+`"}`); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Fatalf("without duplicateOf: got %d %s, want 400", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPatch, tp, "memberNP", `{"statusId":"`+dup+`","duplicateOf":"`+e.pubTask.ID.String()+`"}`)
	mustStatus(t, w, http.StatusOK, "with duplicateOf")
	if got := decodeTask(t, w); got.StatusID != dup {
		t.Errorf("status = %s, want %s", got.StatusID, dup)
	}
	if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, id), "memberNP", "")); len(got) != 1 ||
		got[0].Kind != "duplicate" || got[0].Direction != "outgoing" || got[0].TaskID != e.pubTask.ID.String() {
		t.Errorf("relations = %+v", got)
	}
	if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, e.pubTask.ID), "memberNP", "")); len(got) != 1 ||
		got[0].Kind != "duplicate" || got[0].Direction != "incoming" || got[0].TaskID != id.String() {
		t.Errorf("original relations = %+v", got)
	}
	got := relationEntries(decodeActivities(t, request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/activities", "memberNP", "")))
	if !slices.Equal(got, []string{"relation_added:" + id.String()}) {
		t.Errorf("original activities = %v", got)
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)には、関連の一覧・追加・削除の 3 経路すべてが、
// 存在しないタスクと同じ 404 になる。
func TestRelationAPI_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, relationsPath(e.wsA, e.privTask.ID), "owner", relationBody(e.pubTask.ID, "related"))
	mustStatus(t, w, http.StatusCreated, "create relation")
	var rel apiRelation
	if err := json.Unmarshal(w.Body.Bytes(), &rel); err != nil {
		t.Fatal(err)
	}
	paths := func(id task.ID) []projectReq {
		rp := relationsPath(e.wsA, id)
		return []projectReq{
			{http.MethodGet, rp, ""},
			{http.MethodPost, rp, relationBody(e.pubTask.ID, "blocks")},
			{http.MethodDelete, rp + "/" + rel.ID, ""},
		}
	}
	unknown := paths(task.NewID())
	for _, who := range []string{"adminNP", "memberNP"} {
		for i, r := range paths(e.privTask.ID) {
			w := request(e.router, r.method, r.path, who, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", who, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			if wu := request(e.router, u.method, u.path, who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: hidden %d %s vs unknown %d %s", who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	if got := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, e.privTask.ID), "owner", "")); len(got) != 1 || got[0].ID != rel.ID {
		t.Errorf("relations after = %+v", got)
	}
}

func movePath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/move"
}

func moveBody(p project.ID) string {
	return `{"projectId":"` + uuid.UUID(p).String() + `"}`
}

// 見られない非公開プロジェクトへの移動は、存在しないプロジェクトへの移動と同じ 404 になり、タスクは動かない。移し元を
// 書けても移し先で Viewer なら 403。
func TestMoveAPI_TargetHidden(t *testing.T) {
	e := newTaskEnv(t)
	for _, who := range []string{"adminNP", "memberNP"} {
		w := request(e.router, http.MethodPost, movePath(e.wsA, e.pubTask.ID), who, moveBody(e.priv.ID))
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s to a hidden project: got %d %s, want 404", who, w.Code, w.Body.String())
		}
		if wu := request(e.router, http.MethodPost, movePath(e.wsA, e.pubTask.ID), who, moveBody(project.NewID())); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: hidden %d %s vs unknown %d %s", who, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	if w := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PUB-1"), "owner", ""); w.Code != http.StatusOK || decodeTask(t, w).ID != e.pubTask.ID.String() {
		t.Errorf("PUB-1 after the refused moves: %d %s", w.Code, w.Body.String())
	}

	// owner が MV を作ってタスクを置き、オーナーをワークスペースの Viewer に移す。viewer は MV ではオーナーとして
	// 書けるが、PUB では viewer。
	w := request(e.router, http.MethodPost, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/projects", "owner", `{"key":"MV","name":"MV","visibility":"public"}`)
	mustStatus(t, w, http.StatusCreated, "create MV")
	var mv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &mv); err != nil {
		t.Fatal(err)
	}
	mvID, _ := project.ParseID(mv.ID)
	w = request(e.router, http.MethodPost, tasksBase(e.wsA, mvID), "owner", `{"title":"MV のタスク"}`)
	mustStatus(t, w, http.StatusCreated, "create MV task")
	mvTask, _ := task.ParseID(decodeTask(t, w).ID)
	w = request(e.router, http.MethodPut, projectPath(e.wsA, mvID)+"/owner", "owner", `{"userId":"`+uuid.UUID(e.viewer.ID).String()+`"}`)
	mustStatus(t, w, http.StatusOK, "transfer MV to viewer")
	if w := request(e.router, http.MethodPost, movePath(e.wsA, mvTask), "viewer", moveBody(e.pub.ID)); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("to a project where the mover is a viewer: got %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, movePath(e.wsA, mvTask), "viewer", moveBody(e.priv.ID)); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Errorf("viewer to a hidden project: got %d %s, want 404", w.Code, w.Body.String())
	}
}

// 公開プロジェクトのタスクを非公開プロジェクトへ移した後、移し先の参加者でない人が旧キーを引くと、存在しないキーと
// 同じ 404 になり、新しいキーは応答に出ない。参加者には新しいキーのタスクを返す。
func TestByKey_AliasToPrivate(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, movePath(e.wsA, e.pubTask.ID), "owner", moveBody(e.priv.ID))
	mustStatus(t, w, http.StatusOK, "move")
	if got := decodeTask(t, w); got.Key != "PRIV-2" || got.ID != e.pubTask.ID.String() {
		t.Fatalf("moved = %s %s", got.Key, got.ID)
	}
	for _, who := range []string{"adminNP", "memberNP"} {
		w := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PUB-1"), who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s PUB-1: got %d %s, want 404", who, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "PRIV") {
			t.Errorf("%s: the new key leaked: %s", who, w.Body.String())
		}
		if wu := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PUB-99"), who, ""); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: alias %d %s vs unknown %d %s", who, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	w = request(e.router, http.MethodGet, byKeyPath(e.wsA, "PUB-1"), "owner", "")
	mustStatus(t, w, http.StatusOK, "owner PUB-1")
	if byNew := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PRIV-2"), "owner", ""); byNew.Body.String() != w.Body.String() {
		t.Errorf("old key %s vs new key %s", w.Body.String(), byNew.Body.String())
	}
}

// assigneesOf はタスクの担当者を「種類:ID」で返す。
func assigneesOf(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	mustStatus(t, w, http.StatusOK, "get task")
	var v struct {
		Assignees []struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"assignees"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	out := []string{}
	for _, a := range v.Assignees {
		out = append(out, a.Kind+":"+a.ID)
	}
	slices.Sort(out)
	return out
}

func assigneesBody(ids ...string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, `{"kind":"user","id":"`+id+`"}`)
	}
	return `{"assignees":[` + strings.Join(parts, ",") + `]}`
}

// ワークスペースから外れた人の担当は残り、今の担当者を送り直して新しい人を足すと 200 で両方が残る。
// 新しく足す人がメンバーでなければ、今までどおり 400 unknown assignee。
func TestTaskAPI_KeepsAssigneeWhoLeft(t *testing.T) {
	e := newTaskEnv(t)
	tp := taskPath(e.wsA, e.pubTask.ID)
	left, viewer := uuid.UUID(e.memberNP.ID).String(), uuid.UUID(e.viewer.ID).String()
	mustStatus(t, request(e.router, http.MethodPatch, tp, "owner", assigneesBody(left)), http.StatusOK, "assign memberNP")
	w := request(e.router, http.MethodDelete, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/members/"+left, "adminNP", "")
	mustStatus(t, w, http.StatusNoContent, "remove memberNP from A")

	w = request(e.router, http.MethodPatch, tp, "owner", assigneesBody(left, viewer))
	mustStatus(t, w, http.StatusOK, "resend the left assignee with a new one")
	want := []string{"user:" + left, "user:" + viewer}
	slices.Sort(want)
	if got := assigneesOf(t, request(e.router, http.MethodGet, tp, "owner", "")); !slices.Equal(got, want) {
		t.Errorf("assignees = %v, want %v", got, want)
	}

	w = request(e.router, http.MethodPatch, tp, "owner", assigneesBody(left, viewer, uuid.UUID(e.adminB.ID).String()))
	if w.Code != http.StatusBadRequest || !strings.HasSuffix(errorMessage(t, w), "unknown assignee") {
		t.Errorf("a new non-member: got %d %s, want 400 unknown assignee", w.Code, w.Body.String())
	}
}

// 非公開プロジェクトで親から外してから公開プロジェクトへ移した子の履歴では、非公開の親の ID は、移し先を見られるが
// 移し元に参加していない人には null に置き換わる。参加者には親の ID が見える。
func TestTaskAPI_ActivitiesMaskHiddenParent(t *testing.T) {
	e := newTaskEnv(t)
	parent := e.privTask.ID.String()
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.priv.ID), "owner", `{"title":"子","parentId":"`+parent+`"}`)
	mustStatus(t, w, http.StatusCreated, "create child")
	child, _ := task.ParseID(decodeTask(t, w).ID)
	mustStatus(t, request(e.router, http.MethodPatch, taskPath(e.wsA, child), "owner", `{"parentId":null}`), http.StatusOK, "detach child")
	mustStatus(t, request(e.router, http.MethodPost, movePath(e.wsA, child), "owner", moveBody(e.pub.ID)), http.StatusOK, "move child")

	ap := taskPath(e.wsA, child) + "/activities"
	if w := request(e.router, http.MethodGet, ap, "owner", ""); !strings.Contains(decodeBody(t, w), parent) {
		t.Errorf("owner activities lack the parent: %s", w.Body.String())
	}
	for _, who := range []string{"adminNP", "memberNP"} {
		w := request(e.router, http.MethodGet, ap, who, "")
		if body := decodeBody(t, w); strings.Contains(body, parent) || !strings.Contains(body, `"field":"parent"`) {
			t.Errorf("%s activities = %s", who, body)
		}
	}
}

// decodeBody は 200 の応答の本文を返す。
func decodeBody(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	mustStatus(t, w, http.StatusOK, "request")
	return w.Body.String()
}

func clonePath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/clone"
}

// 複製は 201 で新しいタスクを返し、複製から元への cloned の関連ができる(元側では incoming)。
func TestCloneAPI(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, clonePath(e.wsA, e.pubTask.ID), "memberNP", "")
	mustStatus(t, w, http.StatusCreated, "clone")
	got := decodeTask(t, w)
	src := decodeTask(t, request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "memberNP", ""))
	if got.ID == src.ID || got.Title != src.Title {
		t.Errorf("clone = %+v, source = %+v", got, src)
	}
	cid, _ := task.ParseID(got.ID)
	if rels := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, cid), "memberNP", "")); len(rels) != 1 ||
		rels[0].Kind != "cloned" || rels[0].Direction != "outgoing" || rels[0].TaskID != e.pubTask.ID.String() {
		t.Errorf("clone relations = %+v", rels)
	}
	if rels := decodeRelations(t, request(e.router, http.MethodGet, relationsPath(e.wsA, e.pubTask.ID), "memberNP", "")); len(rels) != 1 ||
		rels[0].Kind != "cloned" || rels[0].Direction != "incoming" || rels[0].TaskID != got.ID {
		t.Errorf("source relations = %+v", rels)
	}
}

func TestCloneAPI_Forbidden(t *testing.T) {
	e := newTaskEnv(t)
	if w := request(e.router, http.MethodPost, clonePath(e.wsA, e.pubTask.ID), "viewer", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("viewer: got %d %s, want 403", w.Code, w.Body.String())
	}
}

func TestCloneAPI_Hidden(t *testing.T) {
	e := newTaskEnv(t)
	for _, id := range []task.ID{e.privTask.ID, task.NewID()} {
		if w := request(e.router, http.MethodPost, clonePath(e.wsA, id), "memberNP", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s: got %d %s, want 404", id, w.Code, w.Body.String())
		}
	}
}

// cloned の関連は複製の API だけが作る。
func TestRelationAPI_ClonedNotAddable(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"相手"}`)
	mustStatus(t, w, http.StatusCreated, "create task")
	other, _ := task.ParseID(decodeTask(t, w).ID)
	w = request(e.router, http.MethodPost, relationsPath(e.wsA, e.pubTask.ID), "owner", relationBody(other, "cloned"))
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Errorf("got %d %s, want 400 validation", w.Code, w.Body.String())
	}
}
