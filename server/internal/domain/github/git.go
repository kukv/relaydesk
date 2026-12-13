package github

import "time"

// TokenScope は、リポジトリを絞って取るインストールのトークンの範囲。Write が false なら読み取りだけ(サンドボックスへ
// 渡す clone 用)、true ならブランチの push と PR の作成に使う書き込み。
type TokenScope struct {
	RepositoryIDs []int64
	Write         bool
}

// Permissions はトークンに付ける権限。読み取りは contents と metadata の読み取りだけ、書き込みは contents と
// pull_requests の書き込みと metadata の読み取り。
func (s TokenScope) Permissions() map[string]string {
	if s.Write {
		return map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}
	}
	return map[string]string{"contents": "read", "metadata": "read"}
}

// BranchInfo は GitHub で読んだブランチ。HeadSHA は先頭のコミット。
type BranchInfo struct {
	Name, HeadSHA string
	Protected     bool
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
	Message, TreeSHA        string
	Parents                 []string
	AuthorName, AuthorEmail string
	AuthoredAt              time.Time
}
