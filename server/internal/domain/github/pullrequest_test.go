package github_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func obs(state github.PRState, draft bool, at time.Time) github.PullRequestObservation {
	return github.PullRequestObservation{
		Repository: 1, Number: 7, Title: "t", Body: "b", HeadRef: "feature", HeadSHA: "abc",
		URL: "https://github.com/o/r/pull/7", State: state, Draft: draft, UpdatedAt: at,
	}
}

func kinds(cs []github.Change) []github.ChangeKind {
	out := []github.ChangeKind{}
	for _, c := range cs {
		out = append(out, c.Kind)
	}
	return out
}

func equalKinds(a, b []github.ChangeKind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNewPullRequest_Changes(t *testing.T) {
	ws := workspace.NewID()
	tests := []struct {
		name     string
		o        github.PullRequestObservation
		announce bool
		want     []github.ChangeKind
	}{
		{"open ready", obs(github.PRStateOpen, false, t0), true, []github.ChangeKind{github.ChangeOpened}},
		{"open draft", obs(github.PRStateOpen, true, t0), true, []github.ChangeKind{}},
		{"merged", obs(github.PRStateMerged, false, t0), true, []github.ChangeKind{github.ChangeMerged}},
		{"closed", obs(github.PRStateClosed, false, t0), true, []github.ChangeKind{github.ChangeClosed}},
		{"open ready no announce", obs(github.PRStateOpen, false, t0), false, []github.ChangeKind{}},
		{"merged no announce", obs(github.PRStateMerged, false, t0), false, []github.ChangeKind{}},
		{"closed no announce", obs(github.PRStateClosed, false, t0), false, []github.ChangeKind{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pr, cs := github.NewPullRequest(ws, tt.o, tt.announce)
			if !equalKinds(kinds(cs), tt.want) {
				t.Fatalf("changes = %v, want %v", kinds(cs), tt.want)
			}
			if pr.WorkspaceID != ws || pr.Number != 7 || pr.Review != github.ReviewNone {
				t.Fatalf("unexpected pr: %+v", pr)
			}
		})
	}
}

func TestAnnouncesFirstSight(t *testing.T) {
	tests := []struct {
		event, action string
		want          bool
	}{
		{"pull_request", "opened", true},
		{"pull_request", "ready_for_review", true},
		{"pull_request", "closed", true},
		{"pull_request", "edited", false},
		{"pull_request", "synchronize", false},
		{"poll", "", false},
		{"poll", "opened", false},
		{"pull_request_review", "opened", false},
	}
	for _, tt := range tests {
		if got := github.AnnouncesFirstSight(tt.event, tt.action); got != tt.want {
			t.Errorf("(%q,%q) = %v, want %v", tt.event, tt.action, got, tt.want)
		}
	}
}

func TestAnnouncesOpened(t *testing.T) {
	tests := []struct {
		event, action string
		want          bool
	}{
		{"pull_request", "opened", true},
		{"pull_request", "ready_for_review", true},
		{"pull_request", "closed", false},
		{"pull_request", "labeled", false},
		{"pull_request", "synchronize", false},
		{"poll", "opened", false},
		{"pull_request_review", "opened", false},
	}
	for _, tt := range tests {
		if got := github.AnnouncesOpened(tt.event, tt.action); got != tt.want {
			t.Errorf("(%q,%q) = %v, want %v", tt.event, tt.action, got, tt.want)
		}
	}
}

// 作成の変化は、レビューを求められる状態でまだ知らせていないときだけ、一度だけ出す。
func TestAnnounceOpened(t *testing.T) {
	ws := workspace.NewID()
	silent := func(o github.PullRequestObservation) github.PullRequest {
		pr, _ := github.NewPullRequest(ws, o, false)
		return pr
	}
	tests := []struct {
		name string
		prev github.PullRequest
		want []github.ChangeKind
	}{
		{"ready, not announced", silent(obs(github.PRStateOpen, false, t0)), []github.ChangeKind{github.ChangeOpened}},
		{"draft", silent(obs(github.PRStateOpen, true, t0)), []github.ChangeKind{}},
		{"closed", silent(obs(github.PRStateClosed, false, t0)), []github.ChangeKind{}},
		{"merged", silent(obs(github.PRStateMerged, false, t0)), []github.ChangeKind{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, cs := tt.prev.AnnounceOpened()
			if !equalKinds(kinds(cs), tt.want) {
				t.Fatalf("changes = %v, want %v", kinds(cs), tt.want)
			}
			if next.OpenedAnnounced != (len(cs) > 0) {
				t.Errorf("OpenedAnnounced = %v", next.OpenedAnnounced)
			}
		})
	}
	t.Run("announced once", func(t *testing.T) {
		p, _ := github.NewPullRequest(ws, obs(github.PRStateOpen, false, t0), true)
		if !p.OpenedAnnounced {
			t.Fatal("NewPullRequest that announced opened must mark it")
		}
		if _, cs := p.AnnounceOpened(); len(cs) != 0 {
			t.Errorf("announced twice: %v", kinds(cs))
		}
	})
}

func TestPullRequestCounts_AllMerged(t *testing.T) {
	tests := []struct {
		name string
		c    github.PullRequestCounts
		want bool
	}{
		{"zero", github.PullRequestCounts{}, false},
		{"2 of 2", github.PullRequestCounts{Merged: 2}, true},
		{"1 of 2", github.PullRequestCounts{Merged: 1, Open: 1}, false},
	}
	for _, tt := range tests {
		if got := tt.c.AllMerged(); got != tt.want {
			t.Errorf("%s: AllMerged = %v, want %v", tt.name, got, tt.want)
		}
	}
	if n := (github.PullRequestCounts{Open: 1, Draft: 2, Merged: 3, Closed: 4}).Total(); n != 10 {
		t.Errorf("Total = %d, want 10", n)
	}
}

func TestObserve_Transitions(t *testing.T) {
	ws := workspace.NewID()
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	base := func(o github.PullRequestObservation) github.PullRequest {
		pr, _ := github.NewPullRequest(ws, o, false)
		return pr
	}
	retitled := obs(github.PRStateOpen, false, at(1))
	retitled.Title = "new"

	tests := []struct {
		name        string
		prev        github.PullRequest
		o           github.PullRequestObservation
		want        []github.ChangeKind
		wantUpdated bool
	}{
		{"draft to ready", base(obs(github.PRStateOpen, true, at(0))), obs(github.PRStateOpen, false, at(1)), []github.ChangeKind{github.ChangeOpened}, true},
		{"ready to draft", base(obs(github.PRStateOpen, false, at(0))), obs(github.PRStateOpen, true, at(1)), []github.ChangeKind{}, true},
		{"open to merged", base(obs(github.PRStateOpen, false, at(0))), obs(github.PRStateMerged, false, at(1)), []github.ChangeKind{github.ChangeMerged}, true},
		{"open to closed", base(obs(github.PRStateOpen, false, at(0))), obs(github.PRStateClosed, false, at(1)), []github.ChangeKind{github.ChangeClosed}, true},
		{"reopen", base(obs(github.PRStateClosed, false, at(0))), obs(github.PRStateOpen, false, at(1)), []github.ChangeKind{}, true},
		{"reopen as draft then ready", base(obs(github.PRStateClosed, true, at(0))), obs(github.PRStateOpen, true, at(1)), []github.ChangeKind{}, true},
		{"merged to merged", base(obs(github.PRStateMerged, false, at(0))), obs(github.PRStateMerged, false, at(1)), []github.ChangeKind{}, false},
		{"title only", base(obs(github.PRStateOpen, false, at(0))), retitled, []github.ChangeKind{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, cs, updated := tt.prev.Observe(tt.o)
			if !equalKinds(kinds(cs), tt.want) {
				t.Errorf("changes = %v, want %v", kinds(cs), tt.want)
			}
			if updated != tt.wantUpdated {
				t.Errorf("updated = %v, want %v", updated, tt.wantUpdated)
			}
			if next.ID != tt.prev.ID {
				t.Errorf("ID must be kept")
			}
		})
	}

	t.Run("ready, draft, ready again announces twice", func(t *testing.T) {
		p := base(obs(github.PRStateOpen, true, at(0)))
		p, cs, _ := p.Observe(obs(github.PRStateOpen, false, at(1)))
		if !equalKinds(kinds(cs), []github.ChangeKind{github.ChangeOpened}) {
			t.Fatalf("1st: %v", kinds(cs))
		}
		p, cs, _ = p.Observe(obs(github.PRStateOpen, true, at(2)))
		if len(cs) != 0 {
			t.Fatalf("draft: %v", kinds(cs))
		}
		_, cs, _ = p.Observe(obs(github.PRStateOpen, false, at(3)))
		if !equalKinds(kinds(cs), []github.ChangeKind{github.ChangeOpened}) {
			t.Fatalf("2nd: %v", kinds(cs))
		}
	})

	t.Run("draft resets the announcement", func(t *testing.T) {
		p, _ := github.NewPullRequest(ws, obs(github.PRStateOpen, false, at(0)), true)
		p, _, _ = p.Observe(obs(github.PRStateOpen, true, at(1)))
		if p.OpenedAnnounced {
			t.Fatal("draft must reset OpenedAnnounced")
		}
		p, cs, _ := p.Observe(obs(github.PRStateOpen, false, at(2)))
		if !equalKinds(kinds(cs), []github.ChangeKind{github.ChangeOpened}) || !p.OpenedAnnounced {
			t.Fatalf("ready again: %v, announced=%v", kinds(cs), p.OpenedAnnounced)
		}
	})
}

func TestObserve_StaleIgnored(t *testing.T) {
	ws := workspace.NewID()
	p, _ := github.NewPullRequest(ws, obs(github.PRStateClosed, false, t0.Add(5*time.Minute)), false)
	next, cs, updated := p.Observe(obs(github.PRStateOpen, false, t0))
	if updated || len(cs) != 0 || next != p {
		t.Fatalf("stale must be ignored: updated=%v changes=%v", updated, cs)
	}
	if !p.IsNewerThan(obs(github.PRStateOpen, false, t0)) || p.IsNewerThan(obs(github.PRStateOpen, false, t0.Add(5*time.Minute))) {
		t.Error("IsNewerThan must be true only for an older observation")
	}
}

func TestParsePRState(t *testing.T) {
	for _, s := range []string{"open", "closed", "merged"} {
		if _, err := github.ParsePRState(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := github.ParsePRState("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("want ErrValidation, got %v", err)
	}
	if !github.PRStateMerged.IsMerged() || !github.PRStateOpen.IsOpen() || !github.PRStateClosed.IsClosed() {
		t.Error("predicates")
	}
}

func TestPullRequestID(t *testing.T) {
	id := github.NewPullRequestID()
	got, err := github.ParsePullRequestID(id.String())
	if err != nil || got != id {
		t.Fatalf("roundtrip: %v %v", got, err)
	}
	if _, err := github.ParsePullRequestID("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("want ErrValidation, got %v", err)
	}
}

func TestAccountType(t *testing.T) {
	a, err := github.ParseAccountType("Organization")
	if err != nil || !a.IsOrganization() {
		t.Fatalf("%v %v", a, err)
	}
	u, err := github.ParseAccountType("User")
	if err != nil || u.IsOrganization() {
		t.Fatalf("%v %v", u, err)
	}
	if _, err := github.ParseAccountType("Bot"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("want ErrValidation, got %v", err)
	}
}

func TestObserve_RepositoryRenamed(t *testing.T) {
	o := obs(github.PRStateOpen, false, t0)
	o.RepositoryName = "o/a"
	p, _ := github.NewPullRequest(workspace.NewID(), o, false)
	if p.RepositoryName != "o/a" {
		t.Fatalf("RepositoryName = %q", p.RepositoryName)
	}
	o.RepositoryName = "o/b"
	next, changes, updated := p.Observe(o)
	if !updated || len(changes) != 0 || next.RepositoryName != "o/b" {
		t.Fatalf("updated=%v changes=%v name=%q", updated, changes, next.RepositoryName)
	}
	// 観測の名前が空なら、保存済みの名前を残す。
	o.RepositoryName = ""
	next, _, updated = next.Observe(o)
	if updated || next.RepositoryName != "o/b" {
		t.Fatalf("empty name: updated=%v name=%q", updated, next.RepositoryName)
	}
}

func TestOpensOnLink(t *testing.T) {
	tests := []struct {
		event, action string
		want          bool
	}{
		{"pull_request", "edited", true},
		{"pull_request", "opened", false},
		{"pull_request", "synchronize", false},
		{"poll", "edited", false},
		{"pull_request_review", "edited", false},
	}
	for _, tt := range tests {
		if got := github.OpensOnLink(tt.event, tt.action); got != tt.want {
			t.Errorf("(%q,%q) = %v, want %v", tt.event, tt.action, got, tt.want)
		}
	}
}

// 新しく紐づいたタスクへの作成の変化は、レビューを求められる状態なら、作成を知らせ済みでも出し、印を立てる。
func TestOpenedForLink(t *testing.T) {
	ws := workspace.NewID()
	silent := func(o github.PullRequestObservation) github.PullRequest {
		pr, _ := github.NewPullRequest(ws, o, false)
		return pr
	}
	announced, _ := github.NewPullRequest(ws, obs(github.PRStateOpen, false, t0), true)
	tests := []struct {
		name string
		prev github.PullRequest
		want []github.ChangeKind
	}{
		{"ready, not announced", silent(obs(github.PRStateOpen, false, t0)), []github.ChangeKind{github.ChangeOpened}},
		{"ready, announced", announced, []github.ChangeKind{github.ChangeOpened}},
		{"draft", silent(obs(github.PRStateOpen, true, t0)), []github.ChangeKind{}},
		{"closed", silent(obs(github.PRStateClosed, false, t0)), []github.ChangeKind{}},
		{"merged", silent(obs(github.PRStateMerged, false, t0)), []github.ChangeKind{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, cs := tt.prev.OpenedForLink()
			if !equalKinds(kinds(cs), tt.want) {
				t.Fatalf("changes = %v, want %v", kinds(cs), tt.want)
			}
			if len(cs) > 0 && !next.OpenedAnnounced {
				t.Error("OpenedAnnounced was not set")
			}
			if len(cs) == 0 && next != tt.prev {
				t.Errorf("changed without a change: %+v", next)
			}
		})
	}
}

// head のリポジトリが base と違う、または消されて 0 ならフォーク(push してはいけない PR)。
func TestPullRequestHead_FromFork(t *testing.T) {
	tests := []struct {
		name       string
		head, base int64
		want       bool
	}{
		{"same repository", 11, 11, false},
		{"other repository", 12, 11, true},
		{"deleted head repository", 0, 11, true},
		{"both unknown", 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := github.PullRequestHead{HeadRepositoryID: tt.head, BaseRepositoryID: tt.base}
			if got := h.FromFork(); got != tt.want {
				t.Errorf("FromFork() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPullRequestHead_Lines(t *testing.T) {
	h := github.PullRequestHead{Additions: 30, Deletions: 12}
	if got := h.Lines(); got != 42 {
		t.Errorf("Lines() = %d, want 42(additions + deletions)", got)
	}
}

// 作者が分かっている PR に、作者の無い観測(古いポーリングの配信など)が来ても作者は消えない。
func TestObserve_KeepsAuthorWhenObservationLacksIt(t *testing.T) {
	renovate := github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	o := obs(github.PRStateOpen, false, t0)
	o.Author = renovate
	p, _ := github.NewPullRequest(workspace.NewID(), o, false)
	if p.Author != renovate {
		t.Fatalf("new: author = %+v, want %+v", p.Author, renovate)
	}
	next, _, updated := p.Observe(obs(github.PRStateOpen, false, t0.Add(time.Minute)))
	if next.Author != renovate {
		t.Errorf("author = %+v, want kept %+v", next.Author, renovate)
	}
	if updated {
		t.Error("an observation without an author must not count as an update")
	}
}

// 作者だけが変わった観測は、項目が変わった(updated)に数える。
func TestObserve_AuthorChangeAloneIsUpdate(t *testing.T) {
	p, _ := github.NewPullRequest(workspace.NewID(), obs(github.PRStateOpen, false, t0), false)
	o := obs(github.PRStateOpen, false, t0.Add(time.Minute))
	o.Author = github.Author{ID: 42, Login: "alice"}
	next, cs, updated := p.Observe(o)
	if !updated || len(cs) != 0 {
		t.Errorf("updated = %v, changes = %v, want updated without changes", updated, kinds(cs))
	}
	if next.Author != o.Author {
		t.Errorf("author = %+v, want %+v", next.Author, o.Author)
	}
}

// 作者は ID が 0 でなければ分かっている。Is は分かっている作者の ID とだけ一致する。
func TestAuthor_IsKnownAndIs(t *testing.T) {
	renovate := github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	if !renovate.IsKnown() || !renovate.Is(github.RenovateBotID) || renovate.Is(42) {
		t.Errorf("renovate: known=%v is=%v", renovate.IsKnown(), renovate.Is(github.RenovateBotID))
	}
	var unknown github.Author
	if unknown.IsKnown() || unknown.Is(0) {
		t.Errorf("zero author: known=%v is(0)=%v", unknown.IsKnown(), unknown.Is(0))
	}
}

// 書き込める作者は、ログイン名で引いた利用者の user.id が作者と同じで、write か admin の人だけ。
func TestAuthor_CanWrite(t *testing.T) {
	for _, tt := range []struct {
		author github.Author
		user   int64
		raw    string
		want   bool
	}{
		{github.Author{ID: 5}, 5, "write", true},
		{github.Author{ID: 5}, 5, "admin", true},
		{github.Author{ID: 5}, 5, "read", false},
		{github.Author{ID: 5}, 5, "none", false},
		{github.Author{ID: 5}, 6, "admin", false},
		{github.Author{}, 0, "admin", false},
	} {
		p, err := github.ParseRepositoryPermission(tt.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := tt.author.CanWrite(github.Collaborator{UserID: tt.user, Permission: p}); got != tt.want {
			t.Errorf("%+v as %d with %s = %v, want %v", tt.author, tt.user, tt.raw, got, tt.want)
		}
	}
	if _, err := github.ParseRepositoryPermission("maintain"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown permission err = %v, want ErrValidation", err)
	}
}
