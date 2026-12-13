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
}
