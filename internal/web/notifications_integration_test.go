// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

// TestNotificationsInTheDashboard checks the inbox: the header's count,
// opening a notification follows its link and marks it read, and the
// settings save what is ticked (ADR 0034).
func TestNotificationsInTheDashboard(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	csrf := d.login.Session.CSRFToken
	if err := d.s.ChangePassword(ctx, d.login.Session, "correct horse battery", "a whole new password", "req_test"); err != nil {
		t.Fatal(err)
	}

	page := d.send(httptest.NewRequest(http.MethodGet, "/notifications", nil)).Body.String()
	m := regexp.MustCompile(`href="/notifications/(ntf_[0-9a-z]+)"[^>]*>(?:<span class="sr-only">Unread: </span>)?Your Araldo password was changed`).FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, `1<span class="sr-only"> unread</span>`) {
		t.Fatalf("the inbox:\n%s", page)
	}
	if unread := d.send(httptest.NewRequest(http.MethodGet, "/notifications?show=unread", nil)).Body.String(); !strings.Contains(unread, m[1]) {
		t.Fatalf("unread only, before opening it:\n%s", unread)
	}
	rec := d.send(httptest.NewRequest(http.MethodGet, "/notifications/"+m[1], nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account" {
		t.Fatalf("opening it: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if page := d.send(httptest.NewRequest(http.MethodGet, "/notifications", nil)).Body.String(); strings.Contains(page, "sr-only\"> unread") ||
		strings.Contains(page, "Unread: ") {
		t.Fatal("still unread after opening it")
	}
	if unread := d.send(httptest.NewRequest(http.MethodGet, "/notifications?show=unread", nil)).Body.String(); strings.Contains(unread, m[1]) ||
		!strings.Contains(unread, "Nothing unread.") {
		t.Fatalf("unread only, after opening it:\n%s", unread)
	}
	if rec := d.send(httptest.NewRequest(http.MethodGet, "/notifications/00000000-0000-0000-0000-000000000000", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("someone else's or no notification: %d", rec.Code)
	}
	// Emails sent before notifications had prefixed IDs link the bare UUID.
	bare, err := id.Parse(id.Notification, m[1])
	if err != nil {
		t.Fatal(err)
	}
	if rec := d.send(httptest.NewRequest(http.MethodGet, "/notifications/"+bare.String(), nil)); rec.Code != http.StatusSeeOther {
		t.Fatalf("an older email's link: %d", rec.Code)
	}
	if rec := d.send(httptest.NewRequest(http.MethodGet, "/notifications/nonsense", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("a malformed link: %d", rec.Code)
	}

	// Settings: only what is ticked stays on.
	form := url.Values{"csrf": {csrf}, "in_app:" + core.NotifyPostApproval: {"1"}, "email:" + core.NotifyChannelReauth: {"1"}}
	r := httptest.NewRequest(http.MethodPost, "/notifications/settings", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := d.send(r); rec.Code != http.StatusSeeOther {
		t.Fatalf("saving the settings: %d", rec.Code)
	}
	choices, err := d.s.NotificationChoices(ctx, d.owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range choices {
		wantInApp, wantEmail := c.Key == core.NotifyPostApproval, c.Key == core.NotifyChannelReauth
		if c.InApp != wantInApp || c.Email != wantEmail {
			t.Errorf("%s: in app %v email %v", c.Key, c.InApp, c.Email)
		}
	}
}

// An org's notification is about its live data, so opening it from a
// session in test mode switches the session to that org, live, before
// following the link; otherwise the page it links to is not found.
func TestNotificationOpensLive(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	const banner = "Test mode · posts go to sandbox channels only"
	if page := d.send(httptest.NewRequest(http.MethodGet, "/", nil)).Body.String(); !strings.Contains(page, banner) {
		t.Fatal("the dashboard starts in test mode")
	}

	// Someone joins: owners get a notification about the org.
	email := "joiner-" + uuid.NewString()[:8] + "@example.com"
	link, _, err := d.s.InviteMember(ctx, d.owner, d.login.Session, email, model.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	u, err := d.s.CreateUser(ctx, email, "Joiner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.AcceptInvitation(ctx, path.Base(link), u, "req_test"); err != nil {
		t.Fatal(err)
	}
	page := d.send(httptest.NewRequest(http.MethodGet, "/notifications", nil)).Body.String()
	m := regexp.MustCompile(`href="/notifications/(ntf_[0-9a-z]+)"[^>]*>(?:<span class="sr-only">Unread: </span>)?` + regexp.QuoteMeta(email) + ` joined`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no joined notification in the inbox:\n%s", page)
	}

	rec := d.send(httptest.NewRequest(http.MethodGet, "/notifications/"+m[1], nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/org/members/"+id.Format(id.User, u.ID) {
		t.Fatalf("opening it: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if page := d.send(httptest.NewRequest(http.MethodGet, "/", nil)).Body.String(); strings.Contains(page, banner) {
		t.Fatal("still in test mode after opening an org's notification")
	}
}
