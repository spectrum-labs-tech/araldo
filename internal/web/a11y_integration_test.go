// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package web_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/spectrum-labs-tech/araldo/internal/platform/threads"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/ads"
	"github.com/spectrum-labs-tech/araldo/internal/analytics"
	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/email"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/store"
	"github.com/spectrum-labs-tech/araldo/internal/tmpl"
	"github.com/spectrum-labs-tech/araldo/internal/web"
)

// TestPagesAreAccessible renders every dashboard page with real data and
// checks the WCAG 2.2 AA rules that markup alone decides (contrast is
// TestContrast's): names for every control, alt text, headings, landmarks,
// a skip link, ids and the references to them, and no change of context on
// input.
func TestPagesAreAccessible(t *testing.T) {
	t.Parallel()
	d := newDash(t, threads.New(http.DefaultClient)) // an OAuth platform, so the apps page has its form
	pages := seedPages(t, d)
	for _, path := range pages {
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d", path, rec.Code)
			continue
		}
		for _, issue := range a11yIssues(rec.Body.String(), true) {
			t.Errorf("%s: %s", path, issue)
		}
	}

	// A form shown again with its problems.
	form := url.Values{"csrf": {d.login.Session.CSRFToken}, "mode": {"content"}, "brand": {d.brand.Slug}, "body": {""}, "publish": {"now"}, "action": {"create"}}
	r := httptest.NewRequest(http.MethodPost, "/posts", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := d.send(r)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid post: %d", rec.Code)
	}
	for _, issue := range a11yIssues(rec.Body.String(), true) {
		t.Errorf("POST /posts (with errors): %s", issue)
	}

	// Signed out.
	srv, err := web.New(d.s, slog.New(slog.NewTextHandler(io.Discard, nil)), web.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/login", "/login/sso"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		for _, issue := range a11yIssues(rec.Body.String(), false) {
			t.Errorf("%s (signed out): %s", path, issue)
		}
	}
}

// seedPages fills d's org with one of everything a page can show and
// returns every signed-in page's path.
func seedPages(t *testing.T, d *dash) []string {
	t.Helper()
	ctx := t.Context()

	// One of everything a page can show.
	tpl, _, err := d.s.CreateTemplate(ctx, d.owner, core.TemplateInput{BrandID: d.brand.ID, Key: "release", Name: "Release", Source: tmpl.Source{
		Body: "Shipped {{.version}}", Examples: []json.RawMessage{json.RawMessage(`{"version":"1.0"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.s.CreateMedia(ctx, d.owner, core.MediaInput{BrandID: d.brand.ID, Data: pngBytes(t, 40, 30), Alt: "A build"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Accessible post"}, Media: []uuid.UUID{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	var target model.Target
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := d.s.PublishDue(ctx, "a11y"); err != nil {
			t.Fatal(err)
		}
		got, err := d.s.Post(ctx, d.owner, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if target = got.Targets[0]; target.Status == model.TargetPublished || time.Now().After(deadline) {
			break
		}
	}
	// Two scheduled posts: the post page's move form, with a swap.
	var scheduled *model.Post
	for range 2 {
		if scheduled, err = d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Later"}, PublishAt: "next_slot"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.s.ConnectAnalyticsSource(ctx, d.owner, core.AnalyticsSourceInput{BrandID: d.brand.ID, Provider: analytics.Sandbox,
		Goals: []string{"Signup"}, Fields: map[string]string{"site": "a11y.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.ConnectAdAccount(ctx, d.owner, core.AdAccountInput{BrandID: d.brand.ID, Network: ads.Sandbox,
		Fields: map[string]string{"name": "Accessible ads"}}); err != nil {
		t.Fatal(err)
	}
	mailAcct, err := d.s.ConnectMailAccount(ctx, d.owner, core.MailAccountInput{BrandID: d.brand.ID, Provider: email.Sandbox, FromName: "News",
		FromEmail: "news@a11y.example", DefaultAudiences: []string{"list-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.SetEmailTheme(ctx, d.owner, d.brand.ID, core.EmailThemeInput{LogoMediaID: &m.ID, PostalAddress: "1 Main St"}); err != nil {
		t.Fatal(err)
	}
	draft, err := d.s.CreateIssue(ctx, d.owner, core.IssueInput{BrandID: d.brand.ID, Subject: "Draft issue", Body: "# Hello\n\n[Go](https://a11y.example){.button}"})
	if err != nil {
		t.Fatal(err)
	}
	nlTpl, _, err := d.s.CreateTemplate(ctx, d.owner, core.TemplateInput{BrandID: d.brand.ID, Key: "weekly", Name: "Weekly", Kind: model.TemplateNewsletter,
		Source: tmpl.Source{Subject: "Week of {{.week}}", PreviewText: "What shipped", Body: "# Week of {{md .week}}\n\n[Go](https://a11y.example){.button}",
			Examples: []json.RawMessage{json.RawMessage(`{"week":"May 4"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	fromTpl, err := d.s.CreateIssue(ctx, d.owner, core.IssueInput{BrandID: d.brand.ID, Template: "weekly", Data: json.RawMessage(`{"week":"May 11"}`)})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := d.s.CreateIssue(ctx, d.owner, core.IssueInput{BrandID: d.brand.ID, Subject: "Scheduled issue", Body: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.ScheduleIssue(ctx, d.owner, queued.ID, time.Now().Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Sent issues, so the results trend shows; the second has clicks its
	// sender counted itself (ADR 0036).
	var sentIssue *model.Issue
	for i, r := range []model.MailResults{{Recipients: 1180, Delivered: 1172, Clicks: 64, Unsubscribes: 3},
		{Recipients: 1200, Delivered: 1191, Clicks: 81, Unsubscribes: 2}} {
		is, err := d.s.CreateIssue(ctx, d.owner, core.IssueInput{BrandID: d.brand.ID, Subject: fmt.Sprintf("Sent issue %d", i+1), Body: "Hello"})
		if err != nil {
			t.Fatal(err)
		}
		dl, at := is.Deliveries[0], time.Now().Add(time.Duration(i-3)*24*time.Hour)
		dl.Status, dl.SentAt, dl.Results = model.DeliverySent, &at, r
		if err := d.st.SaveDeliveryRead(ctx, &dl, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := d.st.SetIssueStatus(ctx, d.owner.OrgID, is.ID, model.IssueSent); err != nil {
			t.Fatal(err)
		}
		sentIssue = is
	}
	unique := int64(97)
	if _, err := d.s.ReportIssueResults(ctx, d.owner, sentIssue.ID, core.ReportResultsInput{Source: "click-server", Clicks: 133,
		UniqueClicks: &unique, AsOf: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_, key, err := d.s.CreateOperatorAPIKey(ctx, d.owner, core.APIKeyInput{Name: "ci", Scopes: []string{"posts:read"}})
	if err != nil {
		t.Fatal(err)
	}
	ep, _, err := d.s.CreateEndpoint(ctx, d.owner, core.EndpointInput{URL: "https://hooks.example.com/araldo", EventTypes: []string{"post.published"}})
	if err != nil {
		t.Fatal(err)
	}
	events, _, err := d.s.Events(ctx, d.owner, "", store.Page{Limit: 1})
	if err != nil || len(events) == 0 {
		t.Fatalf("events: %d, %v", len(events), err)
	}
	chans, err := d.s.Channels(ctx, d.owner, nil)
	if err != nil {
		t.Fatal(err)
	}

	return []string{
		"/", "/posts", "/posts?q=accessible&status=published", "/posts/new", "/posts/" + id.Format(id.Post, p.ID), "/posts/" + id.Format(id.Post, scheduled.ID),
		"/sandbox/" + id.Format(id.Target, target.ID), "/performance", "/performance/analytics/new", "/ads", "/ads/accounts/new", "/ads?tag_url=https://example.com/&tag_campaign=launch",
		"/newsletters", "/newsletters/new", "/newsletters/" + id.Format(id.Issue, draft.ID), "/newsletters/" + id.Format(id.Issue, queued.ID),
		"/newsletters/" + id.Format(id.Issue, fromTpl.ID), "/newsletters/" + id.Format(id.Issue, sentIssue.ID),
		"/mail-accounts/" + id.Format(id.MailAccount, mailAcct.ID), "/mail-accounts/new", "/mail-accounts/new?connection=new",
		"/mail-connections/new", "/mail-connections/" + id.Format(id.MailConnection, *mailAcct.ConnectionID), "/reports", "/reports?month=" + thisMonth(t, d.brand),
		"/media", "/media?brand=" + d.brand.Slug, "/media/new", "/media/" + id.Format(id.Media, m.ID) + "/edit",
		"/templates", "/templates/new", "/templates/" + id.Format(id.Template, tpl.ID),
		"/templates/new?kind=newsletter", "/templates/" + id.Format(id.Template, nlTpl.ID),
		"/channels", "/channels/apps", "/channels/apps/new", "/channels/new", "/channels/new?provider=bluesky", "/channels/" + id.Format(id.Channel, chans[0].ID) + "/reconnect",
		"/brands", "/brands/new", "/brands/" + id.Format(id.Brand, d.brand.ID), "/brands/" + id.Format(id.Brand, d.brand.ID) + "/settings",
		"/brands/" + id.Format(id.Brand, d.brand.ID) + "/email-theme",
		"/keys", "/keys/new", "/keys/" + id.Format(id.APIKey, key.ID), "/cli?device=laptop", "/cli?device=laptop&mode=live", "/webhooks", "/webhooks/new", "/webhooks/" + id.Format(id.WebhookEndpoint, ep.ID),
		"/events", "/events/" + id.Format(id.Event, events[0].ID), "/logs", "/logs?status=4xx", "/api-reference",
		"/org", "/org/invitations/new", "/org/members/" + id.Format(id.User, *d.owner.UserID), "/org/audit", "/org/tasks", "/org/sso", "/account", "/confirm", "/notifications", "/notifications/settings",
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
