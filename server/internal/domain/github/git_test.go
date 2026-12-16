package github_test

import (
	"reflect"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestTokenScope_Permissions(t *testing.T) {
	read := github.TokenScope{RepositoryIDs: []int64{1}}.Permissions()
	if want := map[string]string{"contents": "read", "metadata": "read"}; !reflect.DeepEqual(read, want) {
		t.Errorf("読み取り = %v, want %v", read, want)
	}
	write := github.TokenScope{RepositoryIDs: []int64{1}, Write: true}.Permissions()
	if want := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}; !reflect.DeepEqual(write, want) {
		t.Errorf("書き込み = %v, want %v", write, want)
	}
	review := github.TokenScope{RepositoryIDs: []int64{1}, Review: true}.Permissions()
	if want := map[string]string{"pull_requests": "write", "metadata": "read"}; !reflect.DeepEqual(review, want) {
		t.Errorf("レビュー = %v, want %v(contents を求めない)", review, want)
	}
}

func TestGuardedBranch(t *testing.T) {
	tests := []struct {
		name  string
		b     github.BranchInfo
		rules []string
		want  bool
	}{
		{"署名必須だけ", github.BranchInfo{Protected: true}, []string{"required_signatures"}, false},
		{"全ブランチに付けうる規則だけ", github.BranchInfo{Protected: true}, []string{"required_signatures", "non_fast_forward", "deletion", "required_status_checks"}, false},
		{"規則なし", github.BranchInfo{}, nil, false},
		{"PR の必須", github.BranchInfo{}, []string{"required_signatures", "pull_request"}, true},
		{"更新の制限", github.BranchInfo{}, []string{"update"}, true},
		{"マージキュー", github.BranchInfo{}, []string{"merge_queue"}, true},
		{"従来のブランチ保護", github.BranchInfo{Classic: true}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := github.GuardedBranch(tt.b, tt.rules); got != tt.want {
				t.Errorf("GuardedBranch = %v, want %v", got, tt.want)
			}
		})
	}
}
