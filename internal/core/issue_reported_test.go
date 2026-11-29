// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"errors"
	"testing"
	"time"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

func TestCheckReport(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	n := func(v int64) *int64 { return &v }
	ok := ReportResultsInput{Source: "click-server", Clicks: 12, UniqueClicks: n(9), AsOf: now.Add(-time.Hour)}
	for _, tt := range []struct {
		name  string
		edit  func(*ReportResultsInput)
		param string // "" when valid
	}{
		{"valid", func(*ReportResultsInput) {}, ""},
		{"no unique count", func(in *ReportResultsInput) { in.UniqueClicks = nil }, ""},
		{"no clicks yet", func(in *ReportResultsInput) { in.Clicks, in.UniqueClicks = 0, n(0) }, ""},
		{"a little ahead of the clock", func(in *ReportResultsInput) { in.AsOf = now.Add(4 * time.Minute) }, ""},
		{"source with underscores", func(in *ReportResultsInput) { in.Source = "my_tracker_2" }, ""},
		{"no source", func(in *ReportResultsInput) { in.Source = "" }, "source"},
		{"uppercase source", func(in *ReportResultsInput) { in.Source = "Clicks" }, "source"},
		{"source starting with a hyphen", func(in *ReportResultsInput) { in.Source = "-x" }, "source"},
		{"an address as source", func(in *ReportResultsInput) { in.Source = "reader@brand.example" }, "source"},
		{"long source", func(in *ReportResultsInput) { in.Source = "a234567890123456789012345678901234567890x" }, "source"},
		{"negative clicks", func(in *ReportResultsInput) { in.Clicks = -1 }, "clicks"},
		{"negative unique", func(in *ReportResultsInput) { in.UniqueClicks = n(-1) }, "unique_clicks"},
		{"more unique than clicks", func(in *ReportResultsInput) { in.UniqueClicks = n(13) }, "unique_clicks"},
		{"no as_of", func(in *ReportResultsInput) { in.AsOf = time.Time{} }, "as_of"},
		{"from the future", func(in *ReportResultsInput) { in.AsOf = now.Add(6 * time.Minute) }, "as_of"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := ok
			tt.edit(&in)
			err := checkReport(in, now)
			if tt.param == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Param != tt.param {
				t.Fatalf("got %v, want a problem with %s", err, tt.param)
			}
		})
	}
}

func TestIssueClicks(t *testing.T) {
	t.Parallel()
	sent := []model.IssueDelivery{{Results: model.MailResults{Delivered: 8, Clicks: 1}}, {Results: model.MailResults{Delivered: 3, Clicks: 2}}}
	for _, tt := range []struct {
		name string
		is   model.Issue
		want int64
	}{
		{"nothing sent", model.Issue{}, 0},
		{"the providers' clicks", model.Issue{Deliveries: sent}, 3},
		{"the sender's own, in their place", model.Issue{Deliveries: sent, Reported: []model.ReportedResults{{Source: "click-server", Clicks: 12}}}, 12},
		{"every source's", model.Issue{Deliveries: sent, Reported: []model.ReportedResults{{Clicks: 12}, {Clicks: 5}}}, 17},
		{"reported none yet", model.Issue{Deliveries: sent, Reported: []model.ReportedResults{{Source: "click-server"}}}, 0},
	} {
		if got := tt.is.Clicks(); got != tt.want {
			t.Errorf("%s: %d clicks, want %d", tt.name, got, tt.want)
		}
	}
}
