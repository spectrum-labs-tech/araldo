// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

// TestReportedResultsOverTheAPI checks a sender reporting its own click
// tracker's counts (ADR 0036): only once the issue has gone out, each
// report replacing the last, the same report changing nothing, an older
// one refused, and nothing but counts accepted.
func TestReportedResultsOverTheAPI(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	ctx := t.Context()
	status, acct := c.json(http.MethodPost, "/v1/mail_accounts", map[string]any{"brand": c.brand, "provider": "sandbox",
		"from_name": "Brand", "from_email": "news@brand.example", "default_audiences": []string{"list-1"}})
	if status != http.StatusCreated {
		t.Fatalf("connect: %d %v", status, acct)
	}
	status, is := c.json(http.MethodPost, "/v1/newsletters", map[string]any{"brand": c.brand, "subject": "Deals", "body": "Hello"})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, is)
	}
	nid := is["id"].(string)
	path := "/v1/newsletters/" + nid + "/reported_results"
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	report := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		return c.json(http.MethodPost, path, body)
	}
	if status, got := report(map[string]any{"source": "click-server", "clicks": 3, "as_of": t0}); status != http.StatusConflict ||
		got["code"] != "issue_not_sent" {
		t.Fatalf("a draft: %d %v", status, got)
	}

	// It goes out: the provider counts 8 delivered and 1 click.
	issueID, err := id.Parse(id.Issue, nid)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := c.s.Issue(ctx, c.owner, issueID)
	if err != nil {
		t.Fatal(err)
	}
	dl := cur.Deliveries[0]
	sentAt := t0.Add(-time.Hour)
	dl.Status, dl.SentAt, dl.Results = model.DeliverySent, &sentAt, model.MailResults{Recipients: 8, Delivered: 8, Clicks: 1}
	if err := shared.SaveDeliveryRead(ctx, &dl, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := shared.SetIssueStatus(ctx, c.owner.OrgID, issueID, model.IssueSent); err != nil {
		t.Fatal(err)
	}

	only := func(got map[string]any) map[string]any {
		t.Helper()
		rs, _ := got["reported_results"].([]any)
		if len(rs) != 1 {
			t.Fatalf("reported results: %v", got["reported_results"])
		}
		return rs[0].(map[string]any)
	}
	status, got := report(map[string]any{"source": "click-server", "clicks": 12, "unique_clicks": 9, "as_of": t0})
	if status != http.StatusOK {
		t.Fatalf("report: %d %v", status, got)
	}
	r := only(got)
	if r["source"] != "click-server" || r["clicks"] != 12.0 || r["unique_clicks"] != 9.0 || r["as_of"] != t0.Format(time.RFC3339) {
		t.Fatalf("reported: %v", r)
	}
	if res := got["results"].(map[string]any); res["clicks"] != 1.0 {
		t.Fatalf("the provider's results are kept apart: %v", res)
	}

	// The same report again, as a sender on a schedule sends it.
	if status, got := report(map[string]any{"source": "click-server", "clicks": 12, "unique_clicks": 9, "as_of": t0}); status != http.StatusOK ||
		only(got)["clicks"] != 12.0 {
		t.Fatalf("the same report: %d %v", status, got)
	}
	// An older count, arriving late, never undoes a newer one.
	if status, got := report(map[string]any{"source": "click-server", "clicks": 4, "as_of": t0.Add(-time.Minute)}); status != http.StatusConflict ||
		got["code"] != "results_stale" {
		t.Fatalf("an older count: %d %v", status, got)
	}
	// A correction: newer, with fewer clicks (bots filtered out) and no
	// unique count.
	t1 := t0.Add(30 * time.Minute)
	status, got = report(map[string]any{"source": "click-server", "clicks": 10, "as_of": t1})
	if r := only(got); status != http.StatusOK || r["clicks"] != 10.0 || r["unique_clicks"] != nil || r["as_of"] != t1.Format(time.RFC3339) {
		t.Fatalf("a correction: %d %v", status, got)
	}
	events, _, err := c.s.AuditEventsMatching(ctx, c.owner, core.AuditFilter{Action: "newsletter.results_reported", Target: nid}, core.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("%d audit entries, want 2: the same report again is not one", len(events))
	}

	for _, tt := range []struct {
		name string
		body map[string]any
		code string
	}{
		// Unknown fields are refused before anything is read, so nothing
		// about a recipient can be sent; problems with the counts are 422.
		{"a recipient", map[string]any{"source": "click-server", "clicks": 1, "as_of": t1, "email": "reader@brand.example"}, "parameter_unknown"},
		{"per-link detail", map[string]any{"source": "click-server", "clicks": 1, "as_of": t1, "links": []string{"x"}}, "parameter_unknown"},
		{"no clicks", map[string]any{"source": "click-server", "as_of": t1}, "parameter_missing"},
		{"no as_of", map[string]any{"source": "click-server", "clicks": 1}, "parameter_missing"},
		{"negative", map[string]any{"source": "click-server", "clicks": -1, "as_of": t1}, "parameter_invalid"},
		{"more unique than clicks", map[string]any{"source": "click-server", "clicks": 1, "unique_clicks": 2, "as_of": t1}, "parameter_invalid"},
		{"a source with spaces", map[string]any{"source": "Click Server", "clicks": 1, "as_of": t1}, "parameter_invalid"},
		{"from tomorrow", map[string]any{"source": "click-server", "clicks": 1, "as_of": time.Now().Add(24 * time.Hour)}, "parameter_invalid"},
	} {
		want := http.StatusUnprocessableEntity
		if tt.code == "parameter_unknown" {
			want = http.StatusBadRequest
		}
		if status, got := report(tt.body); status != want || got["code"] != tt.code {
			t.Errorf("%s: %d %v, want %d %s", tt.name, status, got, want, tt.code)
		}
	}

	// At most five sources.
	for i := range core.MaxReportSources - 1 {
		if status, got := report(map[string]any{"source": fmt.Sprintf("tracker-%d", i), "clicks": 1, "as_of": t1}); status != http.StatusOK {
			t.Fatalf("source %d: %d %v", i, status, got)
		}
	}
	if status, got := report(map[string]any{"source": "one-too-many", "clicks": 1, "as_of": t1}); status != http.StatusConflict ||
		got["code"] != "too_many_sources" {
		t.Fatalf("a sixth source: %d %v", status, got)
	}

	status, got = c.json(http.MethodDelete, path+"/tracker-0", nil)
	if rs, _ := got["reported_results"].([]any); status != http.StatusOK || len(rs) != core.MaxReportSources-1 {
		t.Fatalf("remove: %d %v", status, got)
	}
	if status, got := c.json(http.MethodDelete, path+"/tracker-0", nil); status != http.StatusNotFound {
		t.Fatalf("remove again: %d %v", status, got)
	}

	// Someone else's issue is not found.
	other := newClient(t)
	if status, got := other.json(http.MethodPost, path, map[string]any{"source": "click-server", "clicks": 99, "as_of": t1}); status != http.StatusNotFound {
		t.Fatalf("another org: %d %v", status, got)
	}
}
