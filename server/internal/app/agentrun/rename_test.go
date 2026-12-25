package appagentrun_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// registeredApps は、ワークスペース ws に実装用(old-impl)とレビュー用(old-reviewer)の App を登録した、本物の GitHub 連携の
// Service を作る。API はどちらもフェイク。
func registeredApps(t *testing.T, ws workspace.ID, implementer *githubtest.API, reviewer appgithub.API) *appgithub.Service {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	repo := githubtest.NewRepo()
	for id, purpose := range map[int64]github.AppPurpose{1: github.PurposeImplementer, 2: github.PurposeReviewer} {
		reg := uuid.New()
		sealed, err := box.Seal([]byte(`{"private_key":"pem"}`), reg[:])
		if err != nil {
			t.Fatal(err)
		}
		app := github.App{
			Registration: github.AppRegistrationID(reg), WorkspaceID: ws, AppID: id, Slug: "old-impl", Name: "old", HTMLURL: "https://github.example/apps/old",
			Owner: github.Account{ID: 9, Login: "acme", Type: github.AccountOrganization}, Purpose: purpose,
		}
		if purpose.IsReviewer() {
			app.Slug = "old-reviewer"
		}
		if err := repo.SaveApp(context.Background(), app, user.ID(uuid.New()), sealed); err != nil {
			t.Fatal(err)
		}
	}
	return appgithub.NewService(appgithub.Deps{
		Repo: repo, Tx: repo.Tx(), Events: &apptest.Recorder{}, Sealer: box, Now: time.Now,
		Apps: &githubtest.Apps{API: implementer, ReviewerAPI: reviewer},
	})
}

// renamedApp は、GitHub で slug に改名した後の App ID id の App。
func renamedApp(id int64, slug string) github.App {
	return github.App{
		AppID: id, Slug: slug, Name: slug, HTMLURL: "https://github.example/apps/" + slug,
		Owner: github.Account{ID: 9, Login: "acme", Type: github.AccountOrganization},
	}
}

// 実装用・レビュー用の App を GitHub で改名した後(古いスラッグの Bot は 404)も、submit_review はレビューを書ける。
func TestSubmitReview_RenamedApps(t *testing.T) {
	for name, slugs := range map[string][2]string{
		"改名なし":     {"old-impl", "old-reviewer"},
		"実装用を改名":   {"new-impl", "old-reviewer"},
		"レビュー用を改名": {"old-impl", "new-reviewer"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			f.github.implementer.Renamed, f.github.reviewer.Renamed = renamedApp(1, slugs[0]), renamedApp(2, slugs[1])
			f.github.implementer.Bots = map[string]github.ReviewApp{slugs[0]: {UserID: implementerBot}, slugs[1]: {UserID: reviewerBot}}
			f.github.reviewer.AppInstalls = []github.Installation{{ID: reviewerInstallation, AccountID: 9, Account: "acme", AccountType: github.AccountOrganization}}
			f.github.reviewer.Repos = map[github.InstallationID][]github.Repository{reviewerInstallation: {{ID: 101, FullName: "acme/api"}}}
			f.deps.GitHub = registeredApps(t, f.run.WorkspaceID, f.github.implementer, f.github.reviewer)
			f.tools = appagentrun.NewTools(f.deps)

			res, err := f.submit(t, "まとめ", findingIn{"server/api.go", 42, "must", "b"})
			mustSucceed(t, res, err)
			f.written(t)
		})
	}
}

// レビュー用の App を改名した後も、read_pull_request はその App のレビューを通す。
func TestReadPullRequest_RenamedReviewerApp(t *testing.T) {
	f := newPRFixture(t)
	f.github.WritersOf = []int64{1}
	f.github.Bots = map[string]github.ReviewApp{"old-impl": {UserID: implementerBot}, "new-reviewer": {UserID: reviewerBot}}
	reviewer := &githubtest.API{Renamed: renamedApp(2, "new-reviewer")}
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: &recordingSandbox{}, GitHub: registeredApps(t, f.run.WorkspaceID, f.github.API, reviewer),
		Runs: &bindRuns{run: f.run}, DefaultImage: defaultImage, Tx: directTx{},
		WorkRepos:    fakeWorkRepos{{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42}},
		PullRequests: f.prs, Repos: f.resolver,
	})
	res, err := tools.Run(context.Background(), f.run, appagentrun.ToolCall{
		ID: "toolu_1", Name: "read_pull_request", Input: json.RawMessage(`{"repository":"acme/api","number":7}`),
	})
	mustSucceed(t, res, err)
	if len(f.github.ReviewersSeen) != 2 {
		t.Fatalf("reads = %d, want reviews and comments", len(f.github.ReviewersSeen))
	}
	for _, from := range f.github.ReviewersSeen {
		if !from.Allows(reviewerBot) || from.Allows(implementerBot) {
			t.Errorf("reviewers = %+v, want the renamed reviewer app allowed", from)
		}
	}
}

// Bot を引けなかったことをモデルに伝える文で、どちらの App かと、利用者がすることが分かる。GitHub のパスやステータスは
// 出さない(agent のログに残る)。レビュー用の 404 は appgithub が「無い」に変えるので、ここには来ない。
func TestExternalFailure_AppBotError(t *testing.T) {
	const detail = "github api GET /app: status 4xx"
	for name, tt := range map[string]struct {
		purpose github.AppPurpose
		err     error
		want    []string
	}{
		"実装用の 404":     {github.PurposeImplementer, domain.ErrNotFound, []string{"実装用の GitHub App(your-app)", "改名", "管理者", "GitHub 連携"}},
		"レビュー用の 401":   {github.PurposeReviewer, github.ErrRejected, []string{"レビュー用の GitHub App(your-app)", "管理者", "GitHub 連携"}},
		"実装用の 403":     {github.PurposeImplementer, appgithub.PermissionError{Needed: "metadata=read"}, []string{"実装用の GitHub App(your-app)に metadata=read の権限がありません", "管理者"}},
		"権限名の無い 403":   {github.PurposeReviewer, appgithub.PermissionError{}, []string{"レビュー用の GitHub App(your-app)に必要な権限がありません", "管理者"}},
		"一時的な失敗は呼び直す文": {github.PurposeImplementer, appgithub.ErrTransient, []string{"呼び出しが続けて失敗しました"}},
	} {
		t.Run(name, func(t *testing.T) {
			msg, ok := appagentrun.ExternalFailureMessage(appgithub.AppBotError{Purpose: tt.purpose, Slug: "your-app", Err: fmt.Errorf("%w: %s", tt.err, detail)})
			if !ok {
				t.Fatal("is_error にならない")
			}
			for _, s := range tt.want {
				if !strings.Contains(msg, s) {
					t.Errorf("%q に %q が無い", msg, s)
				}
			}
			if strings.Contains(msg, "status") {
				t.Errorf("%q に GitHub の応答の細部が出ている", msg)
			}
		})
	}
	// どの App か分からない権限の不足も、権限名が無いときに文が崩れない。
	if msg, _ := appagentrun.ExternalFailureMessage(appgithub.PermissionError{}); !strings.HasPrefix(msg, "GitHub App に必要な権限がありません。") {
		t.Errorf("permission = %q", msg)
	}
}
