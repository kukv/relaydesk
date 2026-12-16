package github

import "slices"

// TokenScope は、リポジトリを絞って取るインストールのトークンの範囲。Write が false なら読み取りだけ(サンドボックスへ
// 渡す clone 用)、true ならブランチの push と PR の作成に使う書き込み。Review はレビューを書くだけのトークン
// (レビュー用の App。Write とは別のもので、contents を求めない)。
type TokenScope struct {
	RepositoryIDs []int64
	Write         bool
	Review        bool
}

// Permissions はトークンに付ける権限。読み取りは contents と metadata の読み取りだけ、書き込みは contents と
// pull_requests の書き込みと metadata の読み取り、レビューは pull_requests の書き込みと metadata の読み取りだけ。
func (s TokenScope) Permissions() map[string]string {
	if s.Review {
		return map[string]string{"pull_requests": "write", "metadata": "read"}
	}
	if s.Write {
		return map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}
	}
	return map[string]string{"contents": "read", "metadata": "read"}
}

// BranchInfo は GitHub で読んだブランチ。HeadSHA は先頭のコミット。Protected はブランチの API の protected(従来の
// ブランチ保護か ruleset の規則のどれかがあれば true)、Classic は従来のブランチ保護が有効(protection.enabled)。
// push してよいかの判定には Protected でなく GuardedBranch を使う。
type BranchInfo struct {
	Name, HeadSHA string
	Protected     bool
	Classic       bool
}

// GuardedBranch は、人がマージして入れる保護されたブランチかを返す。従来のブランチ保護が有効か、ruleset の規則
// rules(そのブランチに効く規則の type)に pull_request・update・merge_queue のどれかがあれば true。
// 署名の必須・force push の禁止・削除の禁止・CI の必須は全ブランチに付けうる規則なので数えない。数えると、全ブランチに
// 署名の必須の ruleset がある組織では、ブランチの API の protected が全ブランチで true になり、既存のブランチへの
// push がすべて断られる。
func GuardedBranch(b BranchInfo, rules []string) bool {
	return b.Classic || slices.ContainsFunc(rules, func(r string) bool {
		return r == "pull_request" || r == "update" || r == "merge_queue"
	})
}

// RepoInfo は GitHub で読んだリポジトリ。
type RepoInfo struct {
	ID                      int64
	FullName, DefaultBranch string
	Fork                    bool
}

// TreeEntry はツリーを作るときの 1 つのファイル。BlobSHA が空ならそのパスを消す。
type TreeEntry struct {
	Path, Mode string
	BlobSHA    string
}

// NewCommit は作るコミット。
type NewCommit struct {
	Message, TreeSHA string
	Parents          []string
}
