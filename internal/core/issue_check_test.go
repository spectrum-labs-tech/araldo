// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"slices"
	"testing"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/email"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

func TestMissingAudiences(t *testing.T) {
	t.Parallel()
	have := []email.Audience{{ID: "seg-daily", Name: "Daily"}, {ID: "seg-weekly", Name: "Weekly"}}
	for _, tt := range []struct {
		name string
		want []model.Audience
		gone []string
	}{
		{"all there", []model.Audience{{ID: "seg-daily", Name: "Daily"}}, nil},
		{"one deleted", []model.Audience{{ID: "seg-daily", Name: "Daily"}, {ID: "seg-old", Name: "Old list"}}, []string{`"Old list"`}},
		{"unnamed", []model.Audience{{ID: "seg-x"}}, []string{`audience "seg-x"`}},
		{"none", nil, nil},
	} {
		if got := missingAudiences(tt.want, have); !slices.Equal(got, tt.gone) {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.gone)
		}
	}
}

func TestBlockingProblems(t *testing.T) {
	t.Parallel()
	if err := blockingProblems(nil); err != nil {
		t.Errorf("no problems: %v", err)
	}
	if err := blockingProblems([]IssueProblem{{Account: "news", Message: "Could not reach Resend", Unchecked: true}}); err != nil {
		t.Errorf("an unreachable provider blocked approval: %v", err)
	}
	err := blockingProblems([]IssueProblem{
		{Account: "news", Message: "Could not reach Resend", Unchecked: true},
		{Account: "deals", Message: "Resend refused the key."},
	})
	e := apperr.As(err)
	if e.Kind != apperr.KindInvalid || e.Code != "issue_not_ready" || len(e.Problems) != 1 || e.Problems[0].Message != "deals: Resend refused the key." {
		t.Fatalf("got %+v", e)
	}
}
