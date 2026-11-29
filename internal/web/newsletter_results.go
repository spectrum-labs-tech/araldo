// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

// trendIssues is how many sent issues the results trend shows.
const trendIssues = 10

// resultsTrend is how recent sent issues did, newest first: each issue's
// results, and their totals. Recipients per issue stand in for the list's
// size, which providers do not all report.
type resultsTrend struct {
	Rows                            []trendRow
	Delivered, Clicks, Unsubscribes int64
	// Latest is the newest issue's recipients; Change is the difference
	// from the oldest one shown (0 with one issue).
	Latest, Change int64
}

// trendRow is one issue's results; Bar is its recipients as a percentage
// of the most any shown issue had.
type trendRow struct {
	Issue   *model.Issue
	Results model.MailResults
	Bar     int
	// SentAt is when its first copy went out, else when it was to.
	SentAt *time.Time
}

// ClickRate is clicks of delivered across the issues.
func (t *resultsTrend) ClickRate() string { return percent(t.Clicks, t.Delivered) }

// Grew says the list gained recipients over the issues shown.
func (t *resultsTrend) Grew() bool { return t.Change > 0 }

// newTrend summarizes sent issues, given newest first; nil when none was
// sent.
func newTrend(issues []*model.Issue) *resultsTrend {
	t := &resultsTrend{}
	var most int64
	for _, is := range issues {
		if is.Status != model.IssueSent && is.Status != model.IssuePartiallySent {
			continue
		}
		if len(t.Rows) == trendIssues {
			break
		}
		r := sumResults(is)
		t.Rows = append(t.Rows, trendRow{Issue: is, Results: r, SentAt: sentAt(is)})
		t.Delivered += r.Delivered
		t.Clicks += r.Clicks
		t.Unsubscribes += r.Unsubscribes
		most = max(most, r.Recipients)
	}
	if len(t.Rows) == 0 {
		return nil
	}
	for i := range t.Rows {
		if most > 0 {
			t.Rows[i].Bar = int(t.Rows[i].Results.Recipients * 100 / most)
		}
	}
	t.Latest = t.Rows[0].Results.Recipients
	t.Change = t.Latest - t.Rows[len(t.Rows)-1].Results.Recipients
	return t
}

// sentAt is when an issue's first copy went out, or its send time when no
// delivery says.
func sentAt(is *model.Issue) *time.Time {
	var first *time.Time
	for _, d := range is.Deliveries {
		if d.SentAt != nil && (first == nil || d.SentAt.Before(*first)) {
			first = d.SentAt
		}
	}
	if first == nil {
		return is.SendAt
	}
	return first
}

// sumResults adds up an issue's deliveries' results; its clicks are the
// sender's own counts when it reported any (ADR 0036).
func sumResults(is *model.Issue) model.MailResults {
	var r model.MailResults
	for _, d := range is.Deliveries {
		r.Recipients += d.Results.Recipients
		r.Delivered += d.Results.Delivered
		r.Opens += d.Results.Opens
		r.Unsubscribes += d.Results.Unsubscribes
	}
	r.Clicks = is.Clicks()
	return r
}

// issueTrend is the results of a brand's (or every brand's) latest sent
// issues; nil when there are none or they cannot be read, since the page
// shows without them.
func (s *Server) issueTrend(c *reqCtx, brandID *uuid.UUID) *resultsTrend {
	issues, _, err := s.svc.Issues(c.ctx(), c.actor, core.IssueFilter{BrandID: brandID, Status: model.IssueSent}, core.Page{Limit: trendIssues})
	if err != nil {
		return nil
	}
	return newTrend(issues)
}
