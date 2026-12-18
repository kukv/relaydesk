package apptask

import (
	"context"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// IssueChoice は取り込みに選べる GitHub Issue 1 件。Imported はワークスペースで取り込み済みか。Task・Key は
// 取り込んだタスクで、行為者がそのタスクを見られる(Visible)ときだけ入り、見られなければゼロ値。
type IssueChoice struct {
	Issue    github.IssueObservation
	Imported bool
	Task     task.ID
	Key      task.Key
	Visible  bool
}

// ListIssues はプロジェクト pid の作業するリポジトリ repo の、開いている Issue を GitHub の並び(新しい順)で返し、
// ワークスペースで取り込み済みのものに印を付ける。一覧は取り込むためだけに使うので、PermTaskWrite が要る。
// 別のプロジェクトの作業するリポジトリは ErrNotFound。GitHub はトランザクションの外で読む。
func (s *Service) ListIssues(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, repo project.WorkRepositoryID) ([]IssueChoice, error) {
	ps, w, err := s.issueRepository(ctx, actor, ws, pid, repo)
	if err != nil {
		return nil, err
	}
	issues, err := s.issues.OpenIssues(ctx, ws, w)
	if err != nil {
		return nil, err
	}
	imported, err := s.repo.ImportedIssues(ctx, ps.Workspace(), w.GitHubRepositoryID)
	if err != nil {
		return nil, err
	}
	byNumber := make(map[int]ImportedIssue, len(imported))
	for _, i := range imported {
		byNumber[i.Number] = i
	}
	out := make([]IssueChoice, 0, len(issues))
	for _, o := range issues {
		c := IssueChoice{Issue: o}
		if i, ok := byNumber[o.Number]; ok {
			c.Imported, c.Task, c.Key, c.Visible = true, i.Task, i.Key, i.Visible
		}
		out = append(out, c)
	}
	return out, nil
}

// ImportIssue はプロジェクト pid の作業するリポジトリ repo の Issue number を、タスクとして取り込む(PermTaskWrite)。
// タイトル・本文はサーバーが GitHub から読んだ値だけを使い(本文のメンションは無効化する)、ステータスは既定の未着手。
// 番号が 1 未満・閉じている・PR・無い Issue は ErrValidation、同じ Issue をワークスペースで取り込み済みなら ErrConflict。
// GitHub はトランザクションの外で読み、トランザクションの中で権限と(プロジェクトの行を押さえた後に)作業するリポジトリの
// 登録を確かめ直す。ロック順は Create と同じ(ワークスペース(FOR SHARE)→ 既定のステータス(FOR SHARE)→ プロジェクト
// (連番。FOR UPDATE))。
// 取り込んだ本文は外部の人が書いたものなので、メンションから run を立てない(dispatch を呼ばない)。
func (s *Service) ImportIssue(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, repo project.WorkRepositoryID, number int) (TaskView, error) {
	if number < 1 {
		return TaskView{}, fmt.Errorf("%w: invalid issue number", domain.ErrValidation)
	}
	_, w, err := s.issueRepository(ctx, actor, ws, pid, repo)
	if err != nil {
		return TaskView{}, err
	}
	o, err := s.issues.Issue(ctx, ws, w, number)
	if err != nil {
		return TaskView{}, err
	}
	if err := o.Importable(); err != nil {
		return TaskView{}, err
	}
	title := task.TitleFromIssue(o.Title, o.Number)
	body, err := task.BodyFromIssue(o.Body)
	if err != nil {
		return TaskView{}, err
	}
	// 名前は登録の名前でなく、読むのに使った今の名前(登録の後に名前が変わっても URL と揃える)。
	src, err := task.NewIssueSource(w.GitHubRepositoryID, o.RepositoryName, o.Number, o.URL)
	if err != nil {
		return TaskView{}, err
	}
	var created TaskView
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		set, err := s.statuses.LoadSet(ctx, first.Workspace())
		if err != nil {
			return err
		}
		// 既定のステータスも FOR SHARE で押さえ、作る途中で削除されないようにする。
		r, err := s.loadRefs(ctx, first, Fields{Status: set.DefaultOf(status.CategoryNotStarted).ID, SetStatus: true})
		if err != nil {
			return err
		}
		n, err := s.nextNumber(ctx, first)
		if err != nil {
			return err
		}
		// 読んだ後に作業するリポジトリの登録が外されていれば、取り込まない(ErrNotFound)。登録の削除はプロジェクトの行を
		// FOR UPDATE で押さえるので、連番でプロジェクトの行を押さえた後に確かめ、削除と直列にする。
		if _, err := s.workRepos.Find(ctx, first, repo); err != nil {
			return err
		}
		ps, p, err := s.freshScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		t, err := task.Import(ps, n, title, body, r.status, src)
		if err != nil {
			return err
		}
		if err := s.saveCreated(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), t); err != nil {
			return err
		}
		created, err = s.reload(ctx, ps, p, t.ID)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return created, nil
}

// issueRepository は行為者のプロジェクト pid のスコープで PermTaskWrite を確かめ、そのプロジェクトの作業するリポジトリ
// repo を読む。別のプロジェクトのものは ErrNotFound。
func (s *Service) issueRepository(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, repo project.WorkRepositoryID) (access.ProjectScope, project.WorkRepository, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, project.WorkRepository{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, project.WorkRepository{}, err
	}
	w, err := s.workRepos.Find(ctx, ps, repo)
	if err != nil {
		return access.ProjectScope{}, project.WorkRepository{}, err
	}
	return ps, w, nil
}
