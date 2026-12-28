package mcpapi

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// encode は v を JSON にし、null を含まないことを確かめて map で返す(省略できる項目は欠落、一覧は空の配列で出す)。
func encode(t *testing.T, v any) (map[string]any, []byte) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("null")) {
		t.Errorf("JSON must not contain null: %s", raw)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m, raw
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// タスクの変換は、今の app の出力の項目(取り込み元の Issue・作成者・複数の担当者・期間・親・マイルストーン)を落とさない。
func TestToTask_KeepsCurrentFields(t *testing.T) {
	userID, agentID, teamID := uuid.New(), uuid.New(), uuid.New()
	start, due := must(calendar.ParseDate("2027-01-10")), must(calendar.ParseDate("2027-01-31"))
	issue := must(task.NewIssueSource(42, "kukv/relaydesk", 12, "https://github.com/kukv/relaydesk/issues/12"))
	v := apptask.TaskView{
		Task: task.Task{
			ID: task.NewID(), ProjectID: project.NewID(), Title: must(task.NewTitle("取り込んだ Issue")), Body: must(task.NewBody("本文")),
			Period: must(calendar.NewPeriod(start, true, due, true)), Labels: []label.ID{label.NewID()},
			Assignees: []task.Assignee{
				{Kind: task.AssigneeUser, ID: userID}, {Kind: task.AssigneeAgent, ID: agentID}, {Kind: task.AssigneeTeam, ID: teamID},
			},
			MilestoneID: project.NewMilestoneID(), HasMilestone: true, ParentID: task.NewID(), HasParent: true,
			Issue: issue, HasIssue: true, CreatedBy: principal.Principal{Kind: principal.KindUser, ID: userID},
		},
		Key:          must(task.ParseKey("PUB-3")),
		PullRequests: github.PullRequestCounts{Open: 1, Merged: 2},
		CreatedAt:    time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
	}
	m, _ := encode(t, toTask(v))
	if m["key"] != "PUB-3" || m["startDate"] != "2027-01-10" || m["dueDate"] != "2027-01-31" || m["body"] != "本文" {
		t.Errorf("task = %v", m)
	}
	if m["milestoneId"] != v.Task.MilestoneID.String() || m["parentId"] != v.Task.ParentID.String() {
		t.Errorf("milestone/parent = %v / %v", m["milestoneId"], m["parentId"])
	}
	want := map[string]any{"repositoryFullName": "kukv/relaydesk", "number": float64(12), "url": "https://github.com/kukv/relaydesk/issues/12"}
	if got, _ := m["issue"].(map[string]any); !equalMap(got, want) {
		t.Errorf("issue = %v, want %v", m["issue"], want)
	}
	if got, _ := m["createdBy"].(map[string]any); got["kind"] != "user" || got["id"] != userID.String() {
		t.Errorf("createdBy = %v", m["createdBy"])
	}
	as, _ := m["assignees"].([]any)
	var kinds []string
	for _, a := range as {
		kinds = append(kinds, a.(map[string]any)["kind"].(string))
	}
	if len(kinds) != 3 || kinds[0] != "user" || kinds[1] != "agent" || kinds[2] != "team" {
		t.Errorf("assignees = %v", m["assignees"])
	}
	if pr, _ := m["pullRequestCounts"].(map[string]any); pr["open"] != float64(1) || pr["merged"] != float64(2) {
		t.Errorf("pullRequestCounts = %v", m["pullRequestCounts"])
	}
}

// 一覧の 1 件は、1 件の結果(toTask)から本文を除いた形。
func TestToTaskSummary_IsTaskWithoutBody(t *testing.T) {
	v := sampleView()
	v.Task.Body = must(task.NewBody("本文"))
	full, _ := encode(t, toTask(v))
	summary, raw := encode(t, toTasks([]apptask.SummaryView{sampleSummary()})[0])
	if _, ok := summary["body"]; ok {
		t.Errorf("summary has body: %s", raw)
	}
	delete(full, "body")
	for k := range full {
		if _, ok := summary[k]; !ok {
			t.Errorf("summary lacks %s: %s", k, raw)
		}
	}
}

func equalMap(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}

// 期限・担当者・本文などが無いタスクは、省略できる項目を欠落させ、一覧は空の配列で出す(null を出さない)。
func TestToTask_ZeroValues(t *testing.T) {
	m, raw := encode(t, toTask(apptask.TaskView{Task: task.Task{ID: task.NewID()}, Key: must(task.ParseKey("PUB-1"))}))
	for _, k := range []string{"body", "startDate", "dueDate", "milestoneId", "parentId", "issue"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s must be omitted: %s", k, raw)
		}
	}
	for _, k := range []string{"labelIds", "assignees"} {
		if l, ok := m[k].([]any); !ok || len(l) != 0 {
			t.Errorf("%s must be an empty array: %s", k, raw)
		}
	}
}

// PR の紐づけの種類(closes・refs)を落とさず、開いている下書きは draft にする。
func TestToPullRequest(t *testing.T) {
	for _, tc := range []struct {
		kind      github.LinkKind
		state     github.PRState
		draft     bool
		wantState string
	}{
		{github.LinkCloses, github.PRStateOpen, true, "draft"},
		{github.LinkRefs, github.PRStateMerged, false, "merged"},
		{github.LinkCloses, github.PRStateOpen, false, "open"},
	} {
		v := appgithub.PullRequestView{
			PullRequest: github.PullRequest{
				RepositoryName: "kukv/relaydesk", Number: 7, Title: "直す", URL: "https://github.com/kukv/relaydesk/pull/7",
				State: tc.state, Draft: tc.draft, Review: github.ReviewApproved,
			},
			CI: github.CISuccess, Kind: tc.kind,
		}
		m, _ := encode(t, toPullRequest(v))
		if m["kind"] != string(tc.kind) || m["state"] != tc.wantState || m["review"] != "approved" || m["ci"] != "success" || m["number"] != float64(7) {
			t.Errorf("%s/%s: %v", tc.kind, tc.state, m)
		}
	}
}

// 関連は、読んだタスクから見た向きと相手の ID で出し、相手を読めたときだけキーとタイトルを足す(get_task でたどれるように)。
func TestToRelation(t *testing.T) {
	a, b := task.NewID(), task.NewID()
	r := task.Relation{ID: task.NewRelationID(), From: a, To: b, Kind: task.RelationBlocks}
	other := apptask.TaskView{Task: task.Task{ID: b, Title: must(task.NewTitle("相手"))}, Key: must(task.ParseKey("PUB-9"))}
	got := toRelation(r, a, other, true)
	if got.Direction != "outgoing" || got.TaskID != b.String() || got.Kind != "blocks" || got.TaskKey != "PUB-9" || got.TaskTitle != "相手" {
		t.Errorf("from a = %+v", got)
	}
	m, raw := encode(t, toRelation(r, b, apptask.TaskView{}, false))
	if m["direction"] != "incoming" || m["taskId"] != a.String() {
		t.Errorf("from b = %s", raw)
	}
	if _, ok := m["taskKey"]; ok {
		t.Errorf("taskKey must be omitted when the counterpart is not read: %s", raw)
	}
}

// ルールが書いたコメントは書き手を出さずにルールの ID を出し、消したコメントは本文を欠落させる。
func TestToComment(t *testing.T) {
	author := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	byAgent, _ := encode(t, toComment(appcomment.CommentRecord{Comment: comment.Comment{
		ID: comment.NewID(), Author: author, Body: must(comment.NewBody("見ました")), ParentID: comment.NewID(), HasParent: true,
	}}))
	if a, _ := byAgent["author"].(map[string]any); a["kind"] != "agent" || a["id"] != author.ID.String() {
		t.Errorf("author = %v", byAgent)
	}
	if _, ok := byAgent["ruleId"]; ok || byAgent["parentId"] == nil || byAgent["body"] != "見ました" {
		t.Errorf("agent comment = %v", byAgent)
	}
	rule := uuid.New()
	byRule, _ := encode(t, toComment(appcomment.CommentRecord{Comment: comment.Comment{ID: comment.NewID(), Rule: rule, Body: must(comment.NewBody("自動"))}}))
	if _, ok := byRule["author"]; ok || byRule["ruleId"] != rule.String() {
		t.Errorf("rule comment = %v", byRule)
	}
	deleted, raw := encode(t, toComment(appcomment.CommentRecord{Comment: comment.Comment{
		ID: comment.NewID(), Author: author, Deleted: true, EditedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}}))
	if _, ok := deleted["body"]; ok || deleted["deleted"] != true || deleted["editedAt"] == nil {
		t.Errorf("deleted comment = %s", raw)
	}
}

// カタログのメンバーは担当者の候補なので、サービスアカウント(自動化)と閲覧者を外す(web の担当者の候補と同じ)。
func TestToCatalog_OnlyAssignableMembers(t *testing.T) {
	person, sa, viewer, agentID := user.NewID(), user.NewID(), user.NewID(), uuid.New()
	ws := workspace.Workspace{Members: []workspace.Member{
		{Principal: principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(person)}, DisplayName: must(user.NewDisplayName("Alice")), Role: access.RoleMember},
		{Principal: principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(sa)}, DisplayName: must(user.NewDisplayName("自動化")), Role: access.RoleMember, ServiceAccount: true},
		{Principal: principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(viewer)}, DisplayName: must(user.NewDisplayName("Vic")), Role: access.RoleViewer},
		{Principal: principal.Principal{Kind: principal.KindAgent, ID: agentID}, DisplayName: must(user.NewDisplayName("coder")), Role: access.RoleMember},
	}}
	got := toCatalog(nil, nil, ws)
	if len(got.Members) != 2 || got.Members[0].ID != person.String() || got.Members[1].ID != agentID.String() {
		t.Errorf("members = %+v", got.Members)
	}
}

// どの道具の結果も、空の入力から作ると一覧は空の配列、省略できる項目は欠落になり、null を出さない。
func TestOutputs_EmptyListsAndOmittedScalars(t *testing.T) {
	for name, v := range map[string]any{
		"tasks":      listTasksOut{Tasks: toTasks(nil)},
		"search":     toSearch(appsearch.Result{}),
		"catalog":    toCatalog(nil, nil, workspace.Workspace{}),
		"milestones": toMilestones(nil),
	} {
		t.Run(name, func(t *testing.T) { encode(t, v) })
	}
	if m, raw := encode(t, toWorkspace(workspace.Workspace{})); m["description"] != nil {
		t.Errorf("workspace description must be omitted: %s", raw)
	}
	if m, raw := encode(t, toProject(appproject.View{})); m["description"] != nil {
		t.Errorf("project description must be omitted: %s", raw)
	}
}
