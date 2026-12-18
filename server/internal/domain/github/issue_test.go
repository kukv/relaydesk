package github_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestIssueObservation_Importable(t *testing.T) {
	tests := []struct {
		name    string
		obs     github.IssueObservation
		wantErr bool
	}{
		{"開いた Issue", github.IssueObservation{Number: 1, Open: true}, false},
		{"閉じた Issue", github.IssueObservation{Number: 1, Open: false}, true},
		{"PR", github.IssueObservation{Number: 1, Open: true, PullRequest: true}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.obs.Importable()
			if tt.wantErr != (err != nil) {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr && !errors.Is(err, domain.ErrValidation) {
				t.Errorf("err = %v, want ErrValidation", err)
			}
		})
	}
}
