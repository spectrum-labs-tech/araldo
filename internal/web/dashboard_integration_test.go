// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package web_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/platform/linkedin"
	"github.com/spectrum-labs-tech/araldo/internal/platform/threads"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/keyring"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/platform"
	"github.com/spectrum-labs-tech/araldo/internal/platform/sandbox"
	"github.com/spectrum-labs-tech/araldo/internal/store"
	"github.com/spectrum-labs-tech/araldo/internal/web"
)

// One store for the package's tests: a pool per test would exhaust
// Postgres's connections when every package runs at once.
var (
	setupOnce sync.Once
	shared    *store.Store
	setupErr  error
)

// dash is a signed-in owner's dashboard over a fresh org with one brand
// and a sandbox channel imitating Bluesky. Tests never clean up.
type dash struct {
	s     *core.Service
	st    *store.Store
	login *core.LoginResult
	owner core.Actor
	brand *model.Brand
	send  func(*http.Request) *httptest.ResponseRecorder
	// srv serves requests with no session.
	srv http.Handler
}

// newDash is a dashboard signed in as a new org's owner, in test mode, with
// the sandbox and any extra adapters.
func newDash(t *testing.T, extra ...platform.Adapter) *dash {
	t.Helper()
	return newDashWith(t, nil, extra...)
}

// newDashWith is newDash on a server configured by configure.
func newDashWith(t *testing.T, configure func(*core.Config), extra ...platform.Adapter) *dash {
	t.Helper()
	dsn := os.Getenv("ARALDO_TEST_DSN")
	if dsn == "" {
		t.Skip("ARALDO_TEST_DSN not set (task db:up && task test:integration)")
	}
	ctx := t.Context()
	setupOnce.Do(func() {
		shared, setupErr = store.Open(context.Background(), dsn)
		if setupErr == nil {
			setupErr = shared.Migrate(context.Background())
		}
	})
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	st := shared
	mk, err := keyring.ParseMasterKeys("test:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	adapters := append([]platform.Adapter{sandbox.New("https://araldo.test")}, extra...)
	kr := keyring.New(mk, st)
	cfg := core.Config{BaseURL: "https://araldo.test"}
	if configure != nil {
		configure(&cfg)
	}
	s := core.New(st, kr, platform.NewRegistry(adapters...), log, cfg)
	email := fmt.Sprintf("web-%s@example.com", uuid.NewString()[:8])
	u, err := s.CreateUser(ctx, email, "Owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	org, err := s.CreateOrg(ctx, u.ID, "Org "+email)
	if err != nil {
		t.Fatal(err)
	}
	login, err := s.Login(ctx, email, "correct horse battery", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := s.MemberActor(ctx, u.ID, org.ID, false, "req_test")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateBrand(ctx, owner, core.BrandInput{Name: "Araldo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectChannel(ctx, owner, core.ConnectInput{BrandID: b.ID, Provider: platform.Sandbox, Fields: map[string]string{"emulates": "bluesky"}}); err != nil {
		t.Fatal(err)
	}
	srv, err := web.New(s, log, web.Config{})
	if err != nil {
		t.Fatal(err)
	}
	send := func(r *http.Request) *httptest.ResponseRecorder {
		r.AddCookie(&http.Cookie{Name: "araldo_session", Value: login.Token})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		return rec
	}
	return &dash{s: s, st: st, login: login, owner: owner, brand: b, send: send, srv: srv}
}

// noticeOf is the one-time notice a response sets for the next page.
func noticeOf(rec *httptest.ResponseRecorder) string {
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "araldo_notice" && ck.MaxAge > 0 {
			b, _ := base64.RawURLEncoding.DecodeString(ck.Value)
			return string(b)
		}
	}
	return ""
}

// TestPostFormCarriesImages drives the new-post form as a browser would: an
// upload with a preview, which must keep the image (browsers forget files),
// then scheduling with an edited alt text.
func TestPostFormCarriesImages(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	s, login, b, owner, send := d.s, d.login, d.brand, d.owner, d.send
	post := func(fields [][2]string, file []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("csrf", login.Session.CSRFToken)
		for _, f := range fields {
			_ = w.WriteField(f[0], f[1])
		}
		name := "build.png"
		if file == nil {
			name = "" // what browsers send for an empty file input
		}
		fw, _ := w.CreateFormFile("images", name)
		_, _ = fw.Write(file)
		_ = w.Close()
		r := httptest.NewRequest(http.MethodPost, "/posts", &buf)
		r.Header.Set("Content-Type", w.FormDataContentType())
		return send(r)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 64, 48))); err != nil {
		t.Fatal(err)
	}
	form := [][2]string{{"mode", "content"}, {"brand", id.Format(id.Brand, b.ID)}, {"body", "New build"}, {"fit", "error"}, {"publish", "now"}}

	rec := post(append(form, [2]string{"action", "preview"}, [2]string{"new_alt", "Front"}), img.Bytes())
	page := rec.Body.String()
	m := regexp.MustCompile(`name="media" value="(media_[0-9a-z]+)"`).FindStringSubmatch(page)
	if rec.Code != http.StatusOK || m == nil || !strings.Contains(page, `src="/media/`+m[1]+`"`) || !strings.Contains(page, `value="Front"`) {
		t.Fatalf("preview: %d, image kept: %v\n%s", rec.Code, m != nil, page)
	}
	// The same card markup as the template editor's live preview.
	if !strings.Contains(page, `<article class="preview-card">`) || !strings.Contains(page, `<pre class="post-text">New build</pre>`) {
		t.Fatalf("the preview does not show the rendition:\n%s", page)
	}
	mediaRef := m[1]

	// A signed-in upload may run past MaxForm, which bounds every other post.
	if rec := post(append(form, [2]string{"action", "preview"}, [2]string{"pad", strings.Repeat("x", web.MaxForm)}), img.Bytes()); rec.Code != http.StatusOK {
		t.Fatalf("an upload past MaxForm: %d\n%s", rec.Code, rec.Body.String())
	}

	rec = send(httptest.NewRequest(http.MethodGet, "/media/"+mediaRef, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), img.Bytes()) {
		t.Fatalf("GET /media: %d %q, %d bytes", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	rec = post(append(form, [2]string{"action", "create"}, [2]string{"media", mediaRef}, [2]string{"alt_" + mediaRef, "Front view"}), nil)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/posts/post_") {
		t.Fatalf("create: %d %q\n%s", rec.Code, loc, rec.Body)
	}
	pid, err := id.Parse(id.Post, strings.SplitN(strings.TrimPrefix(loc, "/posts/"), "?", 2)[0])
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Post(ctx, owner, pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Media) != 1 || id.Format(id.Media, p.Media[0].ID) != mediaRef || p.Media[0].Alt != "Front view" {
		t.Fatalf("post media %+v", p.Media)
	}
	rec = send(httptest.NewRequest(http.MethodGet, loc, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `src="/media/`+mediaRef+`"`) {
		t.Fatalf("post page: %d, shows the image: %v", rec.Code, strings.Contains(rec.Body.String(), mediaRef))
	}
}

func TestPerformancePage(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	p, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Launch day for the new site"}})
	if err != nil {
		t.Fatal(err)
	}
	var tg model.Target
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := d.s.PublishDue(ctx, "web-test"); err != nil {
			t.Fatal(err)
		}
		got, err := d.s.Post(ctx, d.owner, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if tg = got.Targets[0]; tg.Status == model.TargetPublished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not published: %s", tg.Status)
		}
	}

	// Before any reading the pages say so.
	rec := d.send(httptest.NewRequest(http.MethodGet, "/performance", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Nothing read yet") {
		t.Fatalf("performance before readings: %d\n%s", rec.Code, rec.Body)
	}

	// The collector's work, on this test's own target. Collectors in other
	// tests read due targets in every org and may overwrite it with the
	// sandbox's counts, so it is recorded as the last reading (no next
	// one) until the page shows it.
	views := int64(900)
	var page string
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err := d.st.RecordEngagement(ctx, tg.OrgID, tg.ID, time.Now(), platform.Counts{Likes: 41, Reposts: 7, Replies: 3, Quotes: 1, Views: &views}, nil); err != nil {
			t.Fatal(err)
		}
		rec = d.send(httptest.NewRequest(http.MethodGet, "/performance?days=7&brand="+id.Format(id.Brand, d.brand.ID), nil))
		if page = rec.Body.String(); rec.Code == http.StatusOK && strings.Contains(page, `<td class="text-right">52</td>`) || time.Now().After(deadline) {
			break
		}
	}
	if rec.Code != http.StatusOK || !strings.Contains(page, "Launch day for the new site") || !strings.Contains(page, `<td class="text-right">52</td>`) ||
		!strings.Contains(page, "Written by hand") || !strings.Contains(page, "Sandbox Bluesky") {
		t.Fatalf("performance with a reading: %d\n%s", rec.Code, page)
	}
	rec = d.send(httptest.NewRequest(http.MethodGet, "/posts/"+id.Format(id.Post, p.ID), nil))
	if !strings.Contains(rec.Body.String(), "41 likes · 7 reposts · 3 replies · 1 quotes · 900 views") {
		t.Fatalf("post page lacks its engagement:\n%s", rec.Body)
	}
	rec = d.send(httptest.NewRequest(http.MethodGet, "/posts", nil))
	if !strings.Contains(rec.Body.String(), "<td>52</td>") {
		t.Fatalf("posts list lacks the engagement total:\n%s", rec.Body)
	}
}

func TestRollKeyKeepsTheOldSecretForADay(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	oldKey, k, err := d.s.CreateAPIKey(ctx, d.owner, d.login.Session, core.APIKeyInput{Name: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {d.login.Session.CSRFToken}}
	r := httptest.NewRequest(http.MethodPost, "/keys/"+id.Format(id.APIKey, k.ID)+"/roll", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := d.send(r)
	page := rec.Body.String()
	m := regexp.MustCompile(`id="new-key" class="copy-box">(ald_test_[^<]+)<`).FindStringSubmatch(page)
	if rec.Code != http.StatusOK || m == nil || !strings.Contains(page, "keeps working for 24 hours") {
		t.Fatalf("roll: %d\n%s", rec.Code, page)
	}
	if _, err := d.s.AuthenticateKey(ctx, m[1], ""); err != nil {
		t.Fatalf("the new key: %v", err)
	}
	if _, err := d.s.AuthenticateKey(ctx, oldKey, ""); err != nil {
		t.Fatalf("the old key during the overlap: %v", err)
	}
	// The create form offers each admin scope with what it allows.
	page = d.send(httptest.NewRequest(http.MethodGet, "/keys/new", nil)).Body.String()
	for _, s := range core.AdminScopeInfo() {
		offered := regexp.MustCompile(`value="` + regexp.QuoteMeta(string(s.Scope)) + `"[^>]*> <code>` + regexp.QuoteMeta(string(s.Scope)) +
			`</code>\s*<span class="text-sm text-muted">` + regexp.QuoteMeta(s.Description) + `</span>`)
		if !offered.MatchString(page) {
			t.Errorf("admin scope %s is not offered with its description", s.Scope)
		}
	}
}

func TestKeysListShowsCreatedAndLastUsed(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	plain, k, err := d.s.CreateAPIKey(ctx, d.owner, d.login.Session, core.APIKeyInput{Name: "araldo.dev ci"})
	if err != nil {
		t.Fatal(err)
	}
	row := func() string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, "/keys", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /keys: %d\n%s", rec.Code, rec.Body)
		}
		page := rec.Body.String()
		start := strings.Index(page, `<a href="/keys/`+id.Format(id.APIKey, k.ID)+`">`)
		if start < 0 {
			t.Fatalf("key missing from the list:\n%s", page)
		}
		return page[start : start+strings.Index(page[start:], "</tr>")]
	}
	created := "<td>" + k.CreatedAt.UTC().Format("Jan 2, 2006 15:04 UTC") + "</td>"
	// Last used sits right after Created; Expires also says "never".
	lastUsed := func(r, want string) bool {
		return regexp.MustCompile(regexp.QuoteMeta(created) + `\s*<td>` + regexp.QuoteMeta(want) + `</td>`).MatchString(r)
	}
	if r := row(); !lastUsed(r, "never") {
		t.Fatalf("unused key's row lacks its creation time or says it was used:\n%s", r)
	}
	if _, err := d.s.AuthenticateKey(ctx, plain, ""); err != nil {
		t.Fatal(err)
	}
	if r := row(); !lastUsed(r, "just now") {
		t.Fatalf("used key's row does not show the use:\n%s", r)
	}
}

func TestCreatorsLinkToTheirPages(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	plain, k, err := d.s.CreateOperatorAPIKey(ctx, d.owner, core.APIKeyInput{Name: "araldo.dev staging", Scopes: []string{"posts:read", "posts:write"}})
	if err != nil {
		t.Fatal(err)
	}
	key, err := d.s.AuthenticateKey(ctx, plain, "")
	if err != nil {
		t.Fatal(err)
	}
	byKey, err := d.s.CreatePost(ctx, key, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Posted by the key"}, PublishAt: "next_slot"})
	if err != nil {
		t.Fatal(err)
	}
	byOwner, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Posted by a person"}, PublishAt: "next_slot"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d\n%s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	keyHref := "/keys/" + id.Format(id.APIKey, k.ID)
	memberHref := "/org/members/" + id.Format(id.User, *d.owner.UserID)

	if page := get("/posts/" + id.Format(id.Post, byKey.ID)); !strings.Contains(page, `API key <a href="`+keyHref+`">araldo.dev staging</a>`) {
		t.Fatalf("post by a key does not link to it:\n%s", page)
	}
	if page := get("/posts/" + id.Format(id.Post, byOwner.ID)); !strings.Contains(page, `by <a href="`+memberHref+`">`) {
		t.Fatalf("post by a member does not link to them:\n%s", page)
	}
	page := get(keyHref)
	if !strings.Contains(page, "posts:write") || !strings.Contains(page, "Posted by the key") || strings.Contains(page, "Posted by a person") ||
		!strings.Contains(page, `action="`+keyHref+`/revoke"`) {
		t.Fatalf("key page:\n%s", page)
	}
	page = get(memberHref)
	if !strings.Contains(page, "Posted by a person") || strings.Contains(page, "Posted by the key") || !strings.Contains(page, ">you<") {
		t.Fatalf("member page:\n%s", page)
	}
}

func TestPostsListFiltersAndPages(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	other, err := d.s.CreateBrand(ctx, d.owner, core.BrandInput{Name: "Open B00KS " + uuid.NewString()[:6]})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.ConnectChannel(ctx, d.owner, core.ConnectInput{BrandID: other.ID, Provider: platform.Sandbox, Fields: map[string]string{"emulates": "bluesky"}}); err != nil {
		t.Fatal(err)
	}
	for i := range 27 {
		if _, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: fmt.Sprintf("Build %02d", i)}, PublishAt: "next_slot"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: other.ID, Content: &model.Content{Body: "Open B00KS launch"}, PublishAt: "next_slot"}); err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d\n%s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	rows := func(page string) int { return strings.Count(page, `<td><a href="/posts/post_`) }
	href := regexp.MustCompile(`href="(/posts\?[^"]+)" rel="(prev|next)"`)
	links := func(page string) map[string]string {
		out := map[string]string{}
		for _, m := range href.FindAllStringSubmatch(page, -1) {
			out[m[2]] = html.UnescapeString(m[1])
		}
		return out
	}

	first := get("/posts")
	if rows(first) != 25 || links(first)["next"] == "" || links(first)["prev"] != "" || !strings.Contains(first, `<span class="chip-count">28</span>`) {
		t.Fatalf("first page: %d rows, links %v", rows(first), links(first))
	}
	second := get(links(first)["next"])
	if rows(second) != 3 || links(second)["prev"] == "" || links(second)["next"] != "" {
		t.Fatalf("second page: %d rows, links %v", rows(second), links(second))
	}
	back := get(links(second)["prev"])
	if rows(back) != 25 || !strings.Contains(back, "Open B00KS launch") {
		t.Fatalf("back to the first page: %d rows", rows(back))
	}

	// Filters live in the URL and survive paging.
	page := get("/posts?brand=" + other.Slug)
	if rows(page) != 1 || !strings.Contains(page, "Open B00KS launch") || !strings.Contains(page, `selected>`+other.Name) {
		t.Fatalf("brand filter: %d rows", rows(page))
	}
	page = get("/posts?q=build+0")
	if rows(page) != 10 || strings.Contains(page, "Open B00KS launch") || !strings.Contains(page, `value="build 0"`) {
		t.Fatalf("search: %d rows", rows(page))
	}
	page = get("/posts?status=scheduled&q=build")
	if rows(page) != 25 || !strings.Contains(links(page)["next"], "q=build") || !strings.Contains(links(page)["next"], "status=scheduled") {
		t.Fatalf("filtered paging: %d rows, links %v", rows(page), links(page))
	}
	if !strings.Contains(page, `class="chip" aria-current="true">scheduled`) {
		t.Fatal("the chosen status chip is not marked current")
	}
	// Each target's status is said in words, not only by the pill's color.
	if !regexp.MustCompile(`<span class="sr-only"> \([^)<]+\): [a-z_]+</span>`).MatchString(page) {
		t.Fatal("a target's status is shown only by color")
	}
	if page := get("/posts?status=failed"); rows(page) != 0 || !strings.Contains(page, "No posts match") {
		t.Fatal("an empty filter does not say so")
	}
}

// The page `araldo auth login` opens (ADR 0028): the password first, then a
// short form, then the key alone.
// TestAppsPageLinksPerPlatform checks that each platform's redirect URI
// and developer site sit in a block shown only while that platform is
// chosen, and that the select drives them, so the form shows one
// platform's links at a time (all of them without JavaScript).
func TestAppsPageLinksPerPlatform(t *testing.T) {
	t.Parallel()
	d := newDash(t, threads.New(http.DefaultClient), linkedin.New(http.DefaultClient))
	rec := d.send(httptest.NewRequest(http.MethodGet, "/channels/apps/new", nil))
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, `<select name="provider" data-toggle>`) {
		t.Fatalf("apps page: %d\n%s", rec.Code, page)
	}
	for _, p := range []string{"threads", "linkedin"} {
		block := regexp.MustCompile(`(?s)<div data-when="provider=` + p + `"[^>]*>(.*?)</div>`).FindStringSubmatch(page)
		if block == nil || !strings.Contains(block[1], `id="redirect-`+p+`"`) || !strings.Contains(block[1], "Register the app at") {
			t.Errorf("no block of %s's links: %v", p, block)
		} else if !strings.Contains(block[1], `<ol class="app-guide">`) || !strings.Contains(block[1], "<strong>Client secret</strong> is") {
			t.Errorf("%s's block has no setup guide: %s", p, block[1])
		}
		if !strings.Contains(page, `<li data-when="provider=`+p+`">`) {
			t.Errorf("the guide's developer site for %s is not tied to the choice", p)
		}
	}
	if strings.Contains(page, "max-w-xl") || strings.Contains(page, "form-stack") {
		t.Error("the form is narrower than the page: its setup steps need the width")
	}
	if strings.Contains(page, `<li class="done">`) {
		t.Error("with no app of the org's own, a guide step is ticked off")
	}
}

// TestInviteSomeone drives an invitation through the dashboard: the owner
// invites, gets the link once, and the invitee, with no account, opens it,
// creates one and lands in the org; the link then stops working.
func TestInviteSomeone(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	post := func(send func(*http.Request) *httptest.ResponseRecorder, path string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return send(r)
	}
	anon := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d.srv.ServeHTTP(rec, r)
		return rec
	}
	invitee := fmt.Sprintf("invitee-%s@example.com", uuid.NewString()[:8])
	rec := post(d.send, "/org/invitations", url.Values{"csrf": {d.login.Session.CSRFToken}, "email": {invitee}, "role": {"editor"}})
	page := rec.Body.String()
	m := regexp.MustCompile(`id="invite-link" class="copy-box">https://araldo\.test(/invite/[^<]+)<`).FindStringSubmatch(page)
	if rec.Code != http.StatusOK || m == nil || !strings.Contains(page, "Open invitations") {
		t.Fatalf("inviting: %d\n%s", rec.Code, page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/org with an invitation: %s", issue)
	}
	link := m[1]

	// The owner, signed in as someone else, is told whose invitation it is.
	if page = d.send(httptest.NewRequest(http.MethodGet, link, nil)).Body.String(); !strings.Contains(page, "Sign in as them") &&
		!strings.Contains(page, "sign in as "+invitee) {
		t.Fatalf("the invitation, signed in as someone else:\n%s", page)
	}
	if !strings.Contains(page, "as an <strong>editor</strong>") {
		t.Fatalf("the invitation does not name the role with its article:\n%s", page)
	}

	// The invitee has no account: the page offers one.
	rec = anon(httptest.NewRequest(http.MethodGet, link, nil))
	if page = rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(page, "Create account and join") || !strings.Contains(page, invitee) {
		t.Fatalf("the invitation page: %d\n%s", rec.Code, page)
	}
	for _, issue := range a11yIssues(page, false) {
		t.Errorf("%s: %s", link, issue)
	}
	rec = post(anon, link, url.Values{"name": {"Invitee"}, "password": {"a long enough password"}, "confirm": {"not the same password"}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "do not match") {
		t.Fatalf("mismatched passwords: %d", rec.Code)
	}
	rec = post(anon, link, url.Values{"name": {"Invitee"}, "password": {"a long enough password"}, "confirm": {"a long enough password"}})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/" || !strings.HasPrefix(noticeOf(rec), "Welcome") || strings.Contains(loc, "notice") {
		t.Fatalf("creating the account: %d %q", rec.Code, loc)
	}
	u, err := d.s.UserByEmail(t.Context(), invitee)
	if err != nil {
		t.Fatal(err)
	}
	if mem, err := d.s.Member(t.Context(), d.owner, u.ID); err != nil || mem.Role != model.RoleEditor {
		t.Fatalf("the invitee's membership: %+v, %v", mem, err)
	}
	if rec = anon(httptest.NewRequest(http.MethodGet, link, nil)); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not valid") {
		t.Fatalf("the used link: %d", rec.Code)
	}
}

// TestApproveADevice drives the dashboard's side of the CLI's sign-in: the
// password first, then the code typed (never taken from a link), then one
// click to approve; later the device is signed out from the account.
func TestApproveADevice(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	start, err := d.s.StartDevice(ctx, "araldo CLI on laptop", true, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		form.Set("csrf", d.login.Session.CSRFToken)
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return d.send(r)
	}

	// Outside the password window, the password comes first, then back here.
	d.s.Now = func() time.Time { return time.Now().Add(time.Hour) }
	rec := d.send(httptest.NewRequest(http.MethodGet, "/device", nil))
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/confirm?next=/device" || noticeOf(rec) == "" {
		t.Fatalf("outside the window: %d %q", rec.Code, loc)
	}
	d.s.Now = time.Now

	// A link with the code in it shows the form to type it, not Approve.
	rec = d.send(httptest.NewRequest(http.MethodGet, "/device?code="+start.UserCode, nil))
	page := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(page, `value="approve"`) || !strings.Contains(page, `name="code"`) || strings.Contains(page, start.UserCode) {
		t.Fatalf("a link with the code: %d\n%s", rec.Code, page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/device: %s", issue)
	}

	// Typing the code (in any case) shows what asks, to approve in one click.
	rec = post("/device", url.Values{"code": {strings.ToLower(start.UserCode)}})
	page = rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, `value="approve"`) || !strings.Contains(page, "araldo CLI on laptop") ||
		!strings.Contains(page, "203.0.113.7") || !strings.Contains(page, "<strong>live</strong>") {
		t.Fatalf("the typed code: %d\n%s", rec.Code, page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/device, approving: %s", issue)
	}
	if rec = post("/device", url.Values{"code": {"ZZZZ-ZZZZ"}}); rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "No sign-in is waiting") {
		t.Fatalf("an unknown code: %d", rec.Code)
	}

	rec = post("/device", url.Values{"code": {start.UserCode}, "action": {"approve"}})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.Contains(noticeOf(rec), "is signed in") {
		t.Fatalf("approving: %d %q", rec.Code, loc)
	}
	if _, _, err := d.s.PollDevice(ctx, start.DeviceCode, "req_test"); err != nil {
		t.Fatalf("the CLI's token after approval: %v", err)
	}
	page = d.send(httptest.NewRequest(http.MethodGet, "/account", nil)).Body.String()
	m := regexp.MustCompile(`action="/account/devices/(utok_[^/]+)/revoke"`).FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, "araldo CLI on laptop") {
		t.Fatalf("the account's devices:\n%s", page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/account with a device: %s", issue)
	}
	if rec = post("/account/devices/"+m[1]+"/revoke", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("signing the device out: %d", rec.Code)
	}
	if page = d.send(httptest.NewRequest(http.MethodGet, "/account", nil)).Body.String(); strings.Contains(page, "araldo CLI on laptop") {
		t.Fatal("a signed-out device is still listed")
	}
}

// TestDisabledWebhookOnTheOverview checks that an endpoint Araldo turned off
// is shown on the overview, linking to it, until it is enabled again.
func TestDisabledWebhookOnTheOverview(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	ep, _, err := d.s.CreateEndpoint(ctx, d.owner, core.EndpointInput{URL: "https://stopped.example/hooks", EventTypes: []string{"post.created"}})
	if err != nil {
		t.Fatal(err)
	}
	if page := d.send(httptest.NewRequest(http.MethodGet, "/", nil)).Body.String(); strings.Contains(page, "Webhooks stopped") {
		t.Fatal("a working endpoint is shown as stopped")
	}
	if _, err := d.st.Pool().Exec(ctx, `UPDATE webhook_endpoints SET status = 'disabled', disabled_reason = 'Every delivery failed for 3 days.' WHERE id = $1`, ep.ID); err != nil {
		t.Fatal(err)
	}
	page := d.send(httptest.NewRequest(http.MethodGet, "/", nil)).Body.String()
	if !strings.Contains(page, "Webhooks stopped") || !strings.Contains(page, "/webhooks/"+id.Format(id.WebhookEndpoint, ep.ID)) {
		t.Fatalf("the overview:\n%s", page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/ with a stopped webhook: %s", issue)
	}
}

// TestDeleteTheOrg deletes an org from its page: the name typed wrong is
// refused, typed right it goes, and its owner, in no other org, is asked
// to make one.
func TestDeleteTheOrg(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	o, err := d.s.Org(t.Context(), d.owner)
	if err != nil {
		t.Fatal(err)
	}
	post := func(confirm string) *httptest.ResponseRecorder {
		form := url.Values{"csrf": {d.login.Session.CSRFToken}, "confirm": {confirm}}
		r := httptest.NewRequest(http.MethodPost, "/org/delete", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return d.send(r)
	}
	if page := d.send(httptest.NewRequest(http.MethodGet, "/org", nil)).Body.String(); !strings.Contains(page, "Delete this org") {
		t.Fatal("the owner sees no way to delete the org")
	}
	if rec := post("wrong"); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "exactly") {
		t.Fatalf("a wrong name: %d", rec.Code)
	}
	rec := post(o.Name)
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/" || !strings.Contains(noticeOf(rec), "was deleted") {
		t.Fatalf("deleting: %d %q", rec.Code, loc)
	}
	if _, err := d.s.Org(t.Context(), d.owner); apperr.As(err).Kind != apperr.KindNotFound {
		t.Fatalf("the org after deleting: %v", err)
	}
	if loc := d.send(httptest.NewRequest(http.MethodGet, "/", nil)).Header().Get("Location"); !strings.HasPrefix(loc, "/onboarding") {
		t.Fatalf("the owner, in no org now, goes to %q", loc)
	}
}

// TestRenameAnApp renames a developer app from the apps page, and refuses
// an empty name.
func TestRenameAnApp(t *testing.T) {
	t.Parallel()
	d := newDash(t, threads.New(http.DefaultClient))
	live := d.owner
	live.Livemode = true
	app, err := d.s.CreateProviderApp(t.Context(), live, core.ProviderAppInput{Provider: platform.Threads, ClientID: "c", ClientSecret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	rename := func(name string) *httptest.ResponseRecorder {
		form := url.Values{"csrf": {d.login.Session.CSRFToken}, "name": {name}}
		r := httptest.NewRequest(http.MethodPost, "/channels/apps/"+id.Format(id.ProviderApp, app.ID)+"/rename", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return d.send(r)
	}
	page := d.send(httptest.NewRequest(http.MethodGet, "/channels/apps", nil)).Body.String()
	if !strings.Contains(page, `action="/channels/apps/`+id.Format(id.ProviderApp, app.ID)+`/rename"`) {
		t.Fatalf("no way to rename the app:\n%s", page)
	}
	for _, issue := range a11yIssues(page, true) {
		t.Errorf("/channels/apps with an app: %s", issue)
	}
	// Adding the app ticks off registering and adding it; nothing has
	// connected through it yet, so not the redirect URI or connecting.
	if n := strings.Count(page, `<li class="done">`); n != 2 {
		t.Errorf("with an app added, %d guide steps are done, want 2", n)
	}
	if rec := rename("Posting and ads"); rec.Code != http.StatusSeeOther {
		t.Fatalf("renaming: %d", rec.Code)
	}
	if page = d.send(httptest.NewRequest(http.MethodGet, "/channels/apps", nil)).Body.String(); !strings.Contains(page, `value="Posting and ads"`) {
		t.Fatalf("the new name is not shown:\n%s", page)
	}
	if rec := rename("  "); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an empty name: %d", rec.Code)
	}
	// The audit log names the app by its prefixed ID, like every other object.
	var target string
	if err := d.st.Pool().QueryRow(t.Context(), `SELECT target FROM audit_events WHERE action = 'provider_app.rename' AND org_id = $1`, d.owner.OrgID).Scan(&target); err != nil ||
		target != id.Format(id.ProviderApp, app.ID) {
		t.Fatalf("the rename's audit target: %q, %v", target, err)
	}
}

// TestDashboardDenialsAreAudited checks a member refused an action by their
// role is in the audit log, by route.
func TestDashboardDenialsAreAudited(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	email := fmt.Sprintf("editor-%s@example.com", uuid.NewString()[:8])
	if _, err := d.s.AddMember(ctx, d.owner, d.login.Session, email, model.RoleEditor, "a long enough password"); err != nil {
		t.Fatal(err)
	}
	login, err := d.s.Login(ctx, email, "a long enough password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {login.Session.CSRFToken}, "name": {"Taken over"}}
	r := httptest.NewRequest(http.MethodPost, "/org", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "araldo_session", Value: login.Token})
	rec := httptest.NewRecorder()
	d.srv.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an editor renaming the org: %d", rec.Code)
	}
	var target, code string
	if err := d.st.Pool().QueryRow(ctx, `SELECT target, detail->>'code' FROM audit_events WHERE org_id = $1 AND action = 'access.denied'
		AND actor_user = $2`, d.owner.OrgID, login.User.ID).Scan(&target, &code); err != nil || target != "POST /org" || code != "forbidden" {
		t.Fatalf("the denial: %q %q, %v", target, code, err)
	}
}

func TestConnectTheCLI(t *testing.T) {
	t.Parallel()
	d := newDash(t)

	// Outside the password window it asks for the password before the form,
	// and comes back here with the device.
	d.s.Now = func() time.Time { return time.Now().Add(time.Hour) }
	rec := d.send(httptest.NewRequest(http.MethodGet, "/cli?device=chris-laptop", nil))
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther ||
		loc != "/confirm?next="+url.QueryEscape("/cli?device=chris-laptop") || noticeOf(rec) == "" {
		t.Fatalf("outside the window: %d %q", rec.Code, loc)
	}
	d.s.Now = time.Now

	rec = d.send(httptest.NewRequest(http.MethodGet, "/cli?device=chris-laptop", nil))
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, "<h1>Connect the araldo CLI</h1>") ||
		!strings.Contains(page, `value="araldo CLI on chris-laptop"`) || !strings.Contains(page, "test mode") ||
		strings.Contains(page, "<table") {
		t.Fatalf("the form: %d\n%s", rec.Code, page)
	}
	form := url.Values{"csrf": {d.login.Session.CSRFToken}, "name": {"araldo CLI on chris-laptop"}, "device": {"chris-laptop"},
		"brand": {id.Format(id.Brand, d.brand.ID)}}
	r := httptest.NewRequest(http.MethodPost, "/cli", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = d.send(r)
	page = rec.Body.String()
	m := regexp.MustCompile(`id="new-key" class="copy-box">(ald_test_[^<]+)<`).FindStringSubmatch(page)
	if rec.Code != http.StatusOK || m == nil || !strings.Contains(page, "Paste this test key into your terminal") ||
		strings.Contains(page, "curl") || strings.Contains(page, `action="/cli"`) {
		t.Fatalf("the key: %d\n%s", rec.Code, page)
	}
	a, err := d.s.AuthenticateKey(t.Context(), m[1], "")
	if err != nil || a.BrandID == nil || *a.BrandID != d.brand.ID || a.Livemode {
		t.Fatalf("the new key: %+v, %v (want a test key limited to the brand)", a, err)
	}

	// --live asks for a live key, whichever mode the dashboard shows, and
	// keeps asking for one through the password confirmation.
	d.s.Now = func() time.Time { return time.Now().Add(time.Hour) }
	rec = d.send(httptest.NewRequest(http.MethodGet, "/cli?device=chris-laptop&mode=live", nil))
	if loc := rec.Header().Get("Location"); loc != "/confirm?next="+url.QueryEscape("/cli?device=chris-laptop&mode=live") {
		t.Fatalf("live, outside the window: %d %q", rec.Code, loc)
	}
	d.s.Now = time.Now
	rec = d.send(httptest.NewRequest(http.MethodGet, "/cli?device=chris-laptop&mode=live", nil))
	if page = rec.Body.String(); !strings.Contains(page, "araldo auth login --live") || !strings.Contains(page, `name="mode" value="live"`) {
		t.Fatalf("the live form: %d\n%s", rec.Code, page)
	}
	form.Set("mode", "live")
	form.Del("brand")
	r = httptest.NewRequest(http.MethodPost, "/cli", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	page = d.send(r).Body.String()
	m = regexp.MustCompile(`id="new-key" class="copy-box">(ald_live_[^<]+)<`).FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, "Paste this live key") {
		t.Fatalf("the live key:\n%s", page)
	}
	if a, err = d.s.AuthenticateKey(t.Context(), m[1], ""); err != nil || !a.Livemode {
		t.Fatalf("the new live key: %+v, %v", a, err)
	}
}

// TestDevelopersNavMarksTheCurrentPage checks each developer page lights
// its own sidebar link, and only that one.
func TestDevelopersNavMarksTheCurrentPage(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	_, key, err := d.s.CreateOperatorAPIKey(ctx, d.owner, core.APIKeyInput{Name: "nav", Scopes: []string{"posts:read"}})
	if err != nil {
		t.Fatal(err)
	}
	ep, _, err := d.s.CreateEndpoint(ctx, d.owner, core.EndpointInput{URL: "https://hooks.example.com/nav", EventTypes: []string{"post.published"}})
	if err != nil {
		t.Fatal(err)
	}
	events, _, err := d.s.Events(ctx, d.owner, "", store.Page{Limit: 1})
	if err != nil || len(events) == 0 {
		t.Fatalf("events: %d, %v", len(events), err)
	}
	active := regexp.MustCompile(`<a href="([^"]+)" class="active" aria-current="page">`)
	tests := []struct{ path, want string }{
		{"/keys", "/keys"},
		{"/keys/" + id.Format(id.APIKey, key.ID), "/keys"},
		{"/cli?device=laptop", "/keys"},
		{"/webhooks", "/webhooks"},
		{"/webhooks/" + id.Format(id.WebhookEndpoint, ep.ID), "/webhooks"},
		{"/events", "/events"},
		{"/events/" + id.Format(id.Event, events[0].ID), "/events"},
		{"/logs", "/logs"},
		{"/api-reference", "/api-reference"},
	}
	for _, tt := range tests {
		rec := d.send(httptest.NewRequest(http.MethodGet, tt.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d", tt.path, rec.Code)
			continue
		}
		got := active.FindAllStringSubmatch(rec.Body.String(), -1)
		if len(got) != 1 || got[0][1] != tt.want {
			t.Errorf("GET %s lights %v, want only %s", tt.path, got, tt.want)
		}
	}
}

// TestContextSwitchReturnsToThePage checks switching mode comes back to
// the page it was made from without JavaScript: the server fills the
// form's back field (the path, never the query), and the switch takes
// only a path on this site.
func TestContextSwitchReturnsToThePage(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	page := d.send(httptest.NewRequest(http.MethodGet, "/templates?q=launch", nil)).Body.String()
	if !strings.Contains(page, `<input type="hidden" name="back" value="/templates">`) {
		t.Fatalf("the switch form does not carry the page:\n%s", page)
	}
	tests := []struct{ back, want string }{
		{"/templates", "/templates"},
		{"/posts?q=launch", "/posts?q=launch"},
		{"", "/"},
		{"https://evil.example/", "/"},
		{"//evil.example/", "/"},
		{"/posts/post_123", "/"}, // a record of the other mode
	}
	for _, tt := range tests {
		form := url.Values{"csrf": {d.login.Session.CSRFToken}, "mode": {"test"}, "back": {tt.back}}
		r := httptest.NewRequest(http.MethodPost, "/context", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if rec := d.send(r); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tt.want {
			t.Errorf("back %q: %d to %q, want %q", tt.back, rec.Code, rec.Header().Get("Location"), tt.want)
		}
	}
}

// TestTemplateEditorPreviewsTheBrandsPlatforms checks the server, not the
// editor's script, picks the platforms previewed first: the brand's.
func TestTemplateEditorPreviewsTheBrandsPlatforms(t *testing.T) {
	t.Parallel()
	d := newDash(t) // one brand, with a sandbox channel imitating Bluesky
	page := d.send(httptest.NewRequest(http.MethodGet, "/templates/new", nil)).Body.String()
	if !strings.Contains(page, `data-default-platforms="bluesky"`) {
		t.Fatalf("the preview does not default to the brand's platforms:\n%s", page)
	}
}

// Creating a key needs a recent password: the form asks for it before it
// is filled in, and when it lapses while the form is filled in, what was
// typed comes back after the confirmation. Scopes are listed in order.
func TestNewKeyConfirmsFirst(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	later := func() time.Time { return time.Now().Add(time.Hour) }

	d.s.Now = later
	rec := d.send(httptest.NewRequest(http.MethodGet, "/keys/new", nil))
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/confirm?next="+url.QueryEscape("/keys/new") || noticeOf(rec) == "" {
		t.Fatalf("the form outside the window: %d %q", rec.Code, loc)
	}

	form := url.Values{"csrf": {d.login.Session.CSRFToken}, "name": {"newsletter sync"}, "access": {"restricted"},
		"scopes": {"newsletters:read", "templates:write"}, "expires": {"never"}, "brand": {d.brand.Slug}}
	r := httptest.NewRequest(http.MethodPost, "/keys", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = d.send(r)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/confirm?next=") {
		t.Fatalf("creating outside the window: %d %q", rec.Code, loc)
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	next := u.Query().Get("next")
	if !strings.HasPrefix(next, "/keys/new?") || strings.Contains(next, "csrf") {
		t.Fatalf("next = %q: the form's fields, not its CSRF token", next)
	}

	d.s.Now = time.Now // confirmed
	rec = d.send(httptest.NewRequest(http.MethodGet, next, nil))
	page := rec.Body.String()
	for _, want := range []string{`value="newsletter sync"`, `value="restricted" checked`, `value="newsletters:read" checked`,
		`value="templates:write" checked`, `value="never" selected`} {
		if rec.Code != http.StatusOK || !strings.Contains(page, want) {
			t.Errorf("after confirming, the form lacks %s (%d)", want, rec.Code)
		}
	}
	if strings.Contains(page, `value="posts:read" checked`) {
		t.Error("a scope not chosen is checked")
	}

	var listed []string
	for _, m := range regexp.MustCompile(`name="(?:scopes|admin)" value="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		listed = append(listed, m[1])
	}
	scopes, admin := listed[:len(core.KeyScopes)], listed[len(core.KeyScopes):]
	if !slices.IsSorted(scopes) || !slices.IsSorted(admin) || len(admin) != len(core.AdminScopes) {
		t.Errorf("scopes listed %v, admin scopes %v: want each in order", scopes, admin)
	}
}

// The audit log pages 100 at a time, Older and Newer by cursor, so every
// event can be reached.
func TestAuditLogPages(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	for i := range 105 {
		if err := d.st.RecordAudit(ctx, &model.AuditEvent{ID: id.New(), OrgID: &d.owner.OrgID, Action: "test.page", Target: fmt.Sprintf("thing_%03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(page string) int { return strings.Count(page, "<code>test.page</code>") }
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	first := get("/org/audit")
	older := regexp.MustCompile(`href="(/org/audit\?after=audit_[0-9a-z]+)" rel="next"`).FindStringSubmatch(first)
	if older == nil || strings.Contains(first, `rel="prev"`) || !strings.Contains(first, "thing_104") {
		t.Fatalf("the first page has no Older link, or a Newer one:\n%s", first)
	}
	second := get(older[1])
	newer := regexp.MustCompile(`href="(/org/audit\?before=audit_[0-9a-z]+)" rel="prev"`).FindStringSubmatch(second)
	if !strings.Contains(second, "thing_000") || newer == nil {
		t.Fatalf("the second page: %d of ours, newer %v", rows(second), newer)
	}
	if rows(first)+rows(second) < 105 {
		t.Errorf("the pages hold %d + %d of 105 events", rows(first), rows(second))
	}
	if back := get(newer[1]); !strings.Contains(back, "thing_104") || strings.Contains(back, `rel="prev"`) {
		t.Error("Newer does not lead back to the first page")
	}
	for _, issue := range a11yIssues(second, true) {
		t.Errorf("/org/audit (second page): %s", issue)
	}

	// Filters narrow it, by an action's start and by target, and keep to
	// the link to older entries.
	if err := d.st.RecordAudit(ctx, &model.AuditEvent{ID: id.New(), OrgID: &d.owner.OrgID, Action: "newsletter.approved", Target: "nl_one"}); err != nil {
		t.Fatal(err)
	}
	if got := get("/org/audit?action=newsletter."); !strings.Contains(got, "<code>newsletter.approved</code>") || rows(got) != 0 {
		t.Errorf("by action: %d test rows\n%s", rows(got), got)
	}
	if got := get("/org/audit?target=thing_007"); rows(got) != 1 || !strings.Contains(got, "thing_007") {
		t.Errorf("by target: %d rows", rows(got))
	}
	if got := get("/org/audit?action=test.%25"); !strings.Contains(got, "Nothing matches.") {
		t.Errorf("a percent sign matched as a wildcard:\n%s", got)
	}
	filtered := get("/org/audit?action=test.")
	if m := regexp.MustCompile(`href="(/org/audit\?[^"]+)" rel="next"`).FindStringSubmatch(filtered); m == nil || !strings.Contains(html.UnescapeString(m[1]), "action=test.") {
		t.Errorf("the Older link loses the filter: %v", m)
	}
}

// With more than one brand, the channels list filters by brand.
func TestChannelsFilterByBrand(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d\n%s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if got := get("/channels"); strings.Contains(got, `action="/channels" class=`) {
		t.Fatal("a brand filter with one brand")
	}
	other, err := d.s.CreateBrand(ctx, d.owner, core.BrandInput{Name: "Open B00KS " + uuid.NewString()[:6]})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := d.s.ConnectChannel(ctx, d.owner, core.ConnectInput{BrandID: other.ID, Provider: platform.Sandbox, Fields: map[string]string{"emulates": "mastodon"}})
	if err != nil {
		t.Fatal(err)
	}
	ours, err := d.s.Channels(ctx, d.owner, &d.brand.ID)
	if err != nil || len(ours) != 1 {
		t.Fatalf("the dashboard brand's channels: %v, %v", ours, err)
	}
	all := get("/channels")
	if !strings.Contains(all, id.Format(id.Channel, theirs.ID)) || !strings.Contains(all, id.Format(id.Channel, ours[0].ID)) {
		t.Fatalf("all channels:\n%s", all)
	}
	got := get("/channels?brand=" + id.Format(id.Brand, other.ID))
	if !strings.Contains(got, id.Format(id.Channel, theirs.ID)) || strings.Contains(got, id.Format(id.Channel, ours[0].ID)) {
		t.Fatalf("one brand's channels:\n%s", got)
	}
	for _, issue := range a11yIssues(got, true) {
		t.Errorf("/channels?brand=: %s", issue)
	}
}

// A failed target is called out at the top of its post, linked to the
// target, and the guide explains what to do; a published post's guide is
// about what comes next instead.
func TestPostPageCallsOutFailures(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	settlePost := func(p *model.Post, want model.TargetStatus) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := d.s.PublishDue(ctx, "web-test"); err != nil {
				t.Fatal(err)
			}
			got, err := d.s.Post(ctx, d.owner, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Targets[0].Status == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("target %s, want %s", got.Targets[0].Status, want)
			}
		}
	}
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}

	failed, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Refused"},
		Metadata: map[string]string{"araldo_simulate": "rejected"}})
	if err != nil {
		t.Fatal(err)
	}
	settlePost(failed, model.TargetFailed)
	got := get("/posts/" + id.Format(id.Post, failed.ID))
	anchor := "#target-" + id.Format(id.Target, failed.Targets[0].ID)
	if !strings.Contains(got, "1 of its targets needs you.") || !strings.Contains(got, `href="`+anchor+`"`) ||
		!strings.Contains(got, `id="`+anchor[1:]+`"`) || !strings.Contains(got, "<h2>When a target fails</h2>") {
		t.Fatalf("a failed post:\n%s", got)
	}
	for _, issue := range a11yIssues(got, true) {
		t.Errorf("a failed post: %s", issue)
	}

	ok, err := d.s.CreatePost(ctx, d.owner, core.PostInput{BrandID: d.brand.ID, Content: &model.Content{Body: "Fine"}})
	if err != nil {
		t.Fatal(err)
	}
	settlePost(ok, model.TargetPublished)
	if got := get("/posts/" + id.Format(id.Post, ok.ID)); strings.Contains(got, "needs you") || !strings.Contains(got, "<h2>Published</h2>") {
		t.Fatalf("a published post:\n%s", got)
	}
}
