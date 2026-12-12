package github_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestValidateProjectRepositories(t *testing.T) {
	avail := []github.Repository{{ID: 1}, {ID: 2}}
	tests := []struct {
		name    string
		choices []github.RepositoryChoice
		ok      bool
	}{
		{"empty", nil, true},
		{"one default", []github.RepositoryChoice{{ID: 1, Default: true}, {ID: 2}}, true},
		{"no default", []github.RepositoryChoice{{ID: 1}}, false},
		{"two defaults", []github.RepositoryChoice{{ID: 1, Default: true}, {ID: 2, Default: true}}, false},
		{"duplicate", []github.RepositoryChoice{{ID: 1, Default: true}, {ID: 1}}, false},
		{"unknown", []github.RepositoryChoice{{ID: 3, Default: true}}, false},
	}
	for _, tt := range tests {
		err := github.ValidateProjectRepositories(tt.choices, avail)
		if tt.ok && err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if !tt.ok && !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", tt.name, err)
		}
	}
}
