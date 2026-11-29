// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"context"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/store"
)

// Results a sender counts itself (ADR 0036): a brand whose links go
// through its own click tracker reports that tracker's counts for an
// issue, since the provider cannot see clicks it never redirected.

// MaxReportSources is how many sources may report results for one issue.
const MaxReportSources = 5

// reportClockSkew is how far ahead of Araldo's clock a source's as_of may
// be: a little, for clocks that run fast, never a count from tomorrow.
const reportClockSkew = 5 * time.Minute

var reportSourceRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ReportResultsInput is one source's counts for an issue, as of a moment.
// It replaces whatever that source reported before, so a sender reconciles
// by sending its current totals again; there are only counts, never a
// recipient or anything about one.
type ReportResultsInput struct {
	Source       string
	Clicks       int64
	UniqueClicks *int64
	AsOf         time.Time
}

// checkReport validates a report against the clock.
func checkReport(in ReportResultsInput, now time.Time) error {
	switch {
	case !reportSourceRE.MatchString(in.Source):
		return apperr.Invalid("parameter_invalid", "source",
			"source names the counter: 1 to 40 lowercase letters, digits, hyphens or underscores, starting with a letter or digit.")
	case in.Clicks < 0:
		return apperr.Invalid("parameter_invalid", "clicks", "clicks cannot be negative.")
	case in.UniqueClicks != nil && *in.UniqueClicks < 0:
		return apperr.Invalid("parameter_invalid", "unique_clicks", "unique_clicks cannot be negative.")
	case in.UniqueClicks != nil && *in.UniqueClicks > in.Clicks:
		return apperr.Invalid("parameter_invalid", "unique_clicks", "unique_clicks cannot be more than clicks.")
	case in.AsOf.IsZero():
		return apperr.Invalid("parameter_missing", "as_of", "as_of is when the source counted.")
	case in.AsOf.After(now.Add(reportClockSkew)):
		return apperr.Invalid("parameter_invalid", "as_of", "as_of is in the future.")
	}
	return nil
}

// reportable reports whether an issue has gone out, so it can have results.
func reportable(st model.IssueStatus) bool {
	return st == model.IssueSending || st == model.IssueSent || st == model.IssuePartiallySent
}

// reported finds a source's results on an issue.
func reported(is *model.Issue, source string) *model.ReportedResults {
	for i := range is.Reported {
		if is.Reported[i].Source == source {
			return &is.Reported[i]
		}
	}
	return nil
}

// ReportIssueResults stores one source's counts for an issue that has
// gone out, replacing that source's earlier ones. Sending the same counts
// again changes nothing; counts older than the stored ones are refused
// (409 results_stale), so reports that arrive out of order never undo a
// newer one.
func (s *Service) ReportIssueResults(ctx context.Context, a Actor, issueID uuid.UUID, in ReportResultsInput) (*model.Issue, error) {
	if err := a.require(PermNewslettersWrite); err != nil {
		return nil, err
	}
	if err := checkReport(in, s.Now()); err != nil {
		return nil, err
	}
	in.AsOf = in.AsOf.UTC().Truncate(time.Microsecond)
	var out *model.Issue
	err := s.store.InTx(ctx, func(tx *store.Store) error {
		is, err := s.lockIssue(ctx, tx, a, issueID)
		if err != nil {
			return err
		}
		if !reportable(is.Status) {
			return apperr.Conflict("issue_not_sent", "This issue has not gone out, so it has no results yet.")
		}
		prev := reported(is, in.Source)
		switch {
		case prev == nil && len(is.Reported) >= MaxReportSources:
			return apperr.Conflict("too_many_sources", "An issue takes results from at most %d sources; remove one first.", MaxReportSources)
		case prev != nil && prev.AsOf.After(in.AsOf):
			return apperr.Conflict("results_stale", "%s already reported counts as of %s, after these.", in.Source,
				prev.AsOf.UTC().Format(time.RFC3339))
		}
		changed, err := tx.SaveReportedResults(ctx, a.OrgID, is.ID, model.ReportedResults{Source: in.Source, Clicks: in.Clicks,
			UniqueClicks: in.UniqueClicks, AsOf: in.AsOf})
		if err != nil {
			return err
		}
		if out, err = tx.Issue(ctx, a.OrgID, is.ID); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		// Only a change is audited: a sender reporting on a schedule
		// would otherwise fill the log with the same counts.
		return s.audit(ctx, tx, a, "newsletter.results_reported", id.Format(id.Issue, is.ID), map[string]any{"source": in.Source})
	})
	return out, err
}

// RemoveReportedResults removes one source's counts from an issue.
func (s *Service) RemoveReportedResults(ctx context.Context, a Actor, issueID uuid.UUID, source string) (*model.Issue, error) {
	if err := a.require(PermNewslettersWrite); err != nil {
		return nil, err
	}
	var out *model.Issue
	err := s.store.InTx(ctx, func(tx *store.Store) error {
		is, err := s.lockIssue(ctx, tx, a, issueID)
		if err != nil {
			return err
		}
		removed, err := tx.DeleteReportedResults(ctx, a.OrgID, is.ID, source)
		if err != nil {
			return err
		}
		if !removed {
			return apperr.NotFound("reported results")
		}
		if out, err = tx.Issue(ctx, a.OrgID, is.ID); err != nil {
			return err
		}
		return s.audit(ctx, tx, a, "newsletter.results_removed", id.Format(id.Issue, is.ID), map[string]any{"source": source})
	})
	return out, err
}
