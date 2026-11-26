// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"testing"
	"time"

	"github.com/spectrum-labs-tech/araldo/internal/model"
)

func sentIssue(status model.IssueStatus, recipients, delivered, clicks, unsubs int64) *model.Issue {
	return &model.Issue{Status: status, Deliveries: []model.IssueDelivery{{Results: model.MailResults{
		Recipients: recipients, Delivered: delivered, Clicks: clicks, Unsubscribes: unsubs}}}}
}

func TestNewTrend(t *testing.T) {
	t.Parallel()
	if got := newTrend(nil); got != nil {
		t.Errorf("no issues: %+v", got)
	}
	if got := newTrend([]*model.Issue{sentIssue(model.IssueDraft, 0, 0, 0, 0)}); got != nil {
		t.Errorf("nothing sent: %+v", got)
	}

	// Newest first: the list grew from 8 to 12; the draft is left out.
	got := newTrend([]*model.Issue{
		sentIssue(model.IssueSent, 12, 12, 3, 1),
		sentIssue(model.IssueDraft, 0, 0, 0, 0),
		sentIssue(model.IssuePartiallySent, 10, 9, 1, 0),
		sentIssue(model.IssueSent, 8, 8, 0, 0),
	})
	if got == nil || len(got.Rows) != 3 {
		t.Fatalf("trend: %+v", got)
	}
	if got.Latest != 12 || got.Change != 4 || !got.Grew() || got.Delivered != 29 || got.Clicks != 4 || got.Unsubscribes != 1 {
		t.Errorf("totals: %+v", got)
	}
	if got.ClickRate() != "13.8%" {
		t.Errorf("click rate %s", got.ClickRate())
	}
	if bars := [3]int{got.Rows[0].Bar, got.Rows[1].Bar, got.Rows[2].Bar}; bars != [3]int{100, 83, 66} {
		t.Errorf("bars %v", bars)
	}

	// One issue shows no change; results not yet read draw no bar.
	one := newTrend([]*model.Issue{sentIssue(model.IssueSent, 0, 0, 0, 0)})
	if one.Change != 0 || one.Grew() || one.Rows[0].Bar != 0 || one.ClickRate() != "—" {
		t.Errorf("one unread issue: %+v", one)
	}

	many := make([]*model.Issue, trendIssues+3)
	for i := range many {
		many[i] = sentIssue(model.IssueSent, 5, 5, 0, 0)
	}
	at := time.Date(2026, 11, 24, 19, 1, 0, 0, time.UTC)
	planned := at.Add(-time.Minute)
	withTime := sentIssue(model.IssueSent, 5, 5, 0, 0)
	withTime.SendAt, withTime.Deliveries[0].SentAt = &planned, &at
	if got := newTrend([]*model.Issue{withTime}).Rows[0].SentAt; got == nil || !got.Equal(at) {
		t.Errorf("sent at %v, want the delivery's %v", got, at)
	}
	if n := len(newTrend(many).Rows); n != trendIssues {
		t.Errorf("%d rows, want %d", n, trendIssues)
	}
}
