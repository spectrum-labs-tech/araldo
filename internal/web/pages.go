// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/ads"
	"github.com/spectrum-labs-tech/araldo/internal/analytics"
	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/media"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/newsletter"
	"github.com/spectrum-labs-tech/araldo/internal/platform"
	"github.com/spectrum-labs-tech/araldo/internal/tmpl"
)

func (s *Server) routes() {
	static, _ := fs.Sub(staticFS, "static")
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))

	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("GET /r/{token}", s.sharedReport)
	s.mux.HandleFunc("GET /invite/{token}", s.invitePage)
	s.mux.HandleFunc("POST /invite/{token}", s.inviteSubmit)
	s.mux.HandleFunc("POST /login", s.loginSubmit)
	s.mux.HandleFunc("GET /login/mfa", s.mfaPage)
	s.mux.HandleFunc("POST /login/mfa", s.mfaSubmit)
	s.mux.HandleFunc("GET /unsubscribe/{token}", s.unsubscribePage)
	s.mux.HandleFunc("POST /unsubscribe/{token}", s.unsubscribeSubmit)
	s.mux.HandleFunc("GET /login/forgot", s.forgotPage)
	s.mux.HandleFunc("POST /login/forgot", s.forgotSubmit)
	s.mux.HandleFunc("GET /login/reset/{token}", s.resetPage)
	s.mux.HandleFunc("POST /login/reset/{token}", s.resetSubmit)
	s.mux.HandleFunc("GET /login/sso", s.ssoLoginPage)
	s.mux.HandleFunc("POST /login/sso", s.ssoLoginSubmit)
	s.mux.HandleFunc("GET /login/sso/callback", s.ssoCallback)
	s.mux.HandleFunc("POST /login/passkey/options", s.passkeyLoginOptions)
	s.mux.HandleFunc("POST /login/passkey", s.passkeyLogin)
	s.mux.HandleFunc("POST /login/mfa/passkey/options", s.mfaPasskeyOptions)
	s.mux.HandleFunc("POST /login/mfa/passkey", s.mfaPasskey)
	s.mux.HandleFunc("POST /confirm/passkey/options", s.confirmPasskeyOptions)
	s.mux.HandleFunc("POST /confirm/passkey", s.confirmPasskey)
	s.mux.HandleFunc("POST /account/passkeys/options", s.addPasskeyOptions)
	s.mux.HandleFunc("POST /account/passkeys", s.addPasskey)
	s.mux.HandleFunc("POST /logout", s.logout)
	s.mux.HandleFunc("GET /confirm", s.confirmPage)
	s.mux.HandleFunc("POST /confirm", s.confirmSubmit)
	s.mux.HandleFunc("GET /onboarding", s.onboarding)
	s.mux.HandleFunc("POST /onboarding", s.onboarding)

	s.mux.HandleFunc("GET /{$}", s.app("home", s.home))
	s.mux.HandleFunc("POST /context", s.app("", s.switchContext))

	s.mux.HandleFunc("GET /posts", s.app("posts", s.posts))
	s.mux.HandleFunc("GET /posts/new", s.app("posts", s.newPost))
	s.mux.HandleFunc("POST /posts", s.app("posts", s.createPost))
	s.mux.HandleFunc("GET /posts/{id}", s.app("posts", s.postDetail))
	s.mux.HandleFunc("POST /posts/{id}/cancel", s.app("posts", s.cancelPost))
	s.mux.HandleFunc("POST /posts/{id}/move", s.app("posts", s.movePost))
	s.mux.HandleFunc("POST /posts/{id}/review", s.app("posts", s.reviewPost))
	s.mux.HandleFunc("POST /targets/{id}/retry", s.app("posts", s.retryTarget))
	s.mux.HandleFunc("POST /targets/{id}/published", s.app("posts", s.markPublished))

	s.mux.HandleFunc("GET /templates", s.app("templates", s.templates))
	s.mux.HandleFunc("GET /templates/new", s.app("templates", s.newTemplate))
	s.mux.HandleFunc("POST /templates", s.app("templates", s.createTemplate))
	s.mux.HandleFunc("GET /templates/{id}", s.app("templates", s.templateDetail))
	s.mux.HandleFunc("POST /templates/{id}", s.app("templates", s.saveTemplate))
	s.mux.HandleFunc("POST /templates/{id}/delete", s.app("templates", s.deleteTemplate))
	s.mux.HandleFunc("POST /preview", s.app("templates", s.previewJSON))
	s.mux.HandleFunc("POST /templates/newsletter_preview", s.app("templates", s.newsletterTemplatePreview))

	s.mux.HandleFunc("GET /channels", s.app("channels", s.channels))
	s.mux.HandleFunc("GET /channels/new", s.app("channels", s.newChannel))
	s.mux.HandleFunc("GET /channels/apps", s.app("channels", s.apps))
	s.mux.HandleFunc("GET /channels/apps/new", s.app("channels", s.newApp))
	s.mux.HandleFunc("POST /channels/apps", s.app("channels", s.createApp))
	s.mux.HandleFunc("POST /channels/apps/{id}/rename", s.app("channels", s.renameApp))
	s.mux.HandleFunc("POST /channels/apps/{id}/delete", s.app("channels", s.deleteApp))
	s.mux.HandleFunc("GET /connect/{provider}/start", s.app("channels", s.startConnect))
	s.mux.HandleFunc("GET /connect/{provider}/callback", s.app("channels", s.connectCallback))
	s.mux.HandleFunc("POST /connect/{provider}/choose", s.app("channels", s.chooseConnections))
	s.mux.HandleFunc("POST /channels", s.app("channels", s.createChannel))
	s.mux.HandleFunc("POST /channels/{id}/toggle", s.app("channels", s.toggleChannel))
	s.mux.HandleFunc("POST /channels/{id}/delete", s.app("channels", s.deleteChannel))
	s.mux.HandleFunc("GET /channels/{id}/reconnect", s.app("channels", s.reconnectChannel))
	s.mux.HandleFunc("POST /channels/{id}/reconnect", s.app("channels", s.reconnectChannel))

	s.mux.HandleFunc("GET /brands", s.app("brands", s.brands))
	s.mux.HandleFunc("GET /brands/new", s.app("brands", s.newBrand))
	s.mux.HandleFunc("POST /brands", s.app("brands", s.createBrand))
	s.mux.HandleFunc("GET /brands/{id}", s.app("brands", s.brandOverview))
	s.mux.HandleFunc("GET /brands/{id}/settings", s.app("brands", s.brandSettings))
	s.mux.HandleFunc("POST /brands/{id}", s.app("brands", s.saveBrand))
	s.mux.HandleFunc("GET /brands/{id}/email-theme", s.app("brands", s.brandTheme))
	s.mux.HandleFunc("GET /brands/{id}/email-theme/preview", s.app("brands", s.savedThemePreview))
	s.mux.HandleFunc("POST /brands/{id}/email-theme/preview", s.app("brands", s.themePreview))

	s.mux.HandleFunc("GET /cli", s.app("keys", s.cliPage))
	s.mux.HandleFunc("POST /cli", s.app("keys", s.cliCreateKey))
	s.mux.HandleFunc("GET /keys", s.app("keys", s.keys))
	s.mux.HandleFunc("GET /keys/new", s.app("keys", s.newKey))
	s.mux.HandleFunc("POST /keys", s.app("keys", s.createKey))
	s.mux.HandleFunc("GET /keys/{id}", s.app("keys", s.keyDetail))
	s.mux.HandleFunc("POST /keys/{id}/revoke", s.app("keys", s.revokeKey))
	s.mux.HandleFunc("POST /keys/{id}/roll", s.app("keys", s.rollKey))
	s.mux.HandleFunc("GET /webhooks", s.app("webhooks", s.webhooks))
	s.mux.HandleFunc("GET /webhooks/new", s.app("webhooks", s.newWebhook))
	s.mux.HandleFunc("POST /webhooks", s.app("webhooks", s.createWebhook))
	s.mux.HandleFunc("GET /webhooks/{id}", s.app("webhooks", s.webhookDetail))
	s.mux.HandleFunc("POST /webhooks/{id}", s.app("webhooks", s.updateWebhook))
	s.mux.HandleFunc("POST /webhooks/{id}/roll", s.app("webhooks", s.rollWebhook))
	s.mux.HandleFunc("POST /webhooks/{id}/delete", s.app("webhooks", s.deleteWebhook))
	s.mux.HandleFunc("POST /deliveries/{id}/resend", s.app("webhooks", s.resendDelivery))
	s.mux.HandleFunc("GET /api-reference", s.app("reference", func(c *reqCtx) error {
		return s.page(c, "api_reference", "reference", "API reference", struct {
			*apiDoc
			Base string
		}{s.doc, baseURL(c)})
	}))
	s.mux.HandleFunc("GET /events", s.app("events", s.events))
	s.mux.HandleFunc("GET /logs", s.app("requests", s.requests))
	s.mux.HandleFunc("GET /events/{id}", s.app("events", s.eventDetail))

	s.mux.HandleFunc("GET /org", s.app("org", s.orgPage))
	s.mux.HandleFunc("POST /org", s.app("org", s.saveOrg))
	s.mux.HandleFunc("POST /org/delete", s.app("org", s.deleteOrg))
	s.mux.HandleFunc("GET /org/invitations/new", s.app("org", s.newInvitation))
	s.mux.HandleFunc("POST /org/invitations", s.app("org", s.inviteMember))
	s.mux.HandleFunc("POST /org/invitations/{id}/revoke", s.app("org", s.revokeInvitation))
	s.mux.HandleFunc("GET /org/members/{id}", s.app("org", s.memberDetail))
	s.mux.HandleFunc("POST /org/members/{id}", s.app("org", s.changeMember))
	s.mux.HandleFunc("GET /org/audit", s.app("org", s.audit))
	s.mux.HandleFunc("GET /org/tasks", s.app("org", s.tasks))
	s.mux.HandleFunc("GET /org/billing", s.app("billing", s.billing))
	s.mux.HandleFunc("GET /org/sso", s.app("org", s.ssoPage))
	s.mux.HandleFunc("POST /org/sso", s.app("org", s.saveSSO))
	s.mux.HandleFunc("POST /org/sso/delete", s.app("org", s.deleteSSO))
	s.mux.HandleFunc("POST /org/sso/domains", s.app("org", s.ssoDomain))
	s.mux.HandleFunc("POST /org/sso/require", s.app("org", s.requireSSO))

	s.mux.HandleFunc("GET /notifications", s.app("account", s.notificationsPage))
	s.mux.HandleFunc("POST /notifications/read", s.app("account", s.readAllNotifications))
	s.mux.HandleFunc("GET /notifications/settings", s.app("account", s.notificationSettings))
	s.mux.HandleFunc("POST /notifications/settings", s.app("account", s.saveNotificationSettings))
	s.mux.HandleFunc("POST /notifications/email", s.app("account", s.saveEmailSetting))
	s.mux.HandleFunc("GET /notifications/{id}", s.app("account", s.openNotification))
	s.mux.HandleFunc("GET /account", s.app("account", s.accountPage))
	s.mux.HandleFunc("GET /device", s.app("account", s.devicePage))
	s.mux.HandleFunc("POST /device", s.app("account", s.deviceSubmit))
	s.mux.HandleFunc("POST /account/devices/{id}/revoke", s.app("account", s.revokeDevice))
	s.mux.HandleFunc("POST /account/mfa/begin", s.app("account", s.accountMFABegin))
	s.mux.HandleFunc("POST /account/mfa/confirm", s.app("account", s.accountMFAConfirm))
	s.mux.HandleFunc("POST /account/mfa/disable", s.app("account", s.accountMFADisable))
	s.mux.HandleFunc("POST /account/recovery-codes", s.app("account", s.accountRecoveryCodes))
	s.mux.HandleFunc("POST /account/password", s.app("account", s.accountPassword))
	s.mux.HandleFunc("POST /account/passkeys/{id}/delete", s.app("account", s.deletePasskey))

	s.mux.HandleFunc("GET /sandbox/{id}", s.app("posts", s.sandboxPost))
	s.mux.HandleFunc("GET /media/{id}", s.app("posts", s.mediaFile))
	s.mux.HandleFunc("GET /media", s.app("media", s.mediaLibrary))
	s.mux.HandleFunc("GET /media/new", s.app("media", s.newMedia))
	s.mux.HandleFunc("POST /media", s.app("media", s.uploadMedia))
	s.mux.HandleFunc("GET /media/{id}/edit", s.app("media", s.mediaDetail))
	s.mux.HandleFunc("POST /media/{id}", s.app("media", s.saveMedia))
	s.mux.HandleFunc("POST /media/{id}/delete", s.app("media", s.deleteMediaItem))
	s.mux.HandleFunc("GET /performance", s.app("performance", s.performance))
	s.mux.HandleFunc("GET /performance/analytics/new", s.app("performance", s.newAnalytics))
	s.mux.HandleFunc("POST /performance/analytics", s.app("performance", s.connectAnalytics))
	s.mux.HandleFunc("POST /performance/analytics/{id}/delete", s.app("performance", s.deleteAnalytics))
	s.mux.HandleFunc("GET /ads", s.app("ads", s.adsPage))
	s.mux.HandleFunc("GET /ads/accounts/new", s.app("ads", s.newAdAccount))
	s.mux.HandleFunc("POST /ads/accounts", s.app("ads", s.connectAdAccount))
	s.mux.HandleFunc("POST /ads/accounts/{id}/delete", s.app("ads", s.deleteAdAccount))
	s.mux.HandleFunc("GET /reports", s.app("reports", s.reportsPage))
	s.mux.HandleFunc("POST /reports/shares", s.app("reports", s.shareReport))
	s.mux.HandleFunc("POST /reports/recipients", s.app("reports", s.reportRecipients))
	s.mux.HandleFunc("POST /reports/shares/{id}/revoke", s.app("reports", s.unshareReport))
	s.mux.HandleFunc("GET /newsletters", s.app("newsletters", s.newslettersPage))
	s.mux.HandleFunc("GET /mail-accounts/new", s.app("newsletters", s.newMailAccount))
	s.mux.HandleFunc("POST /mail-accounts", s.app("newsletters", s.connectMailAccount))
	s.mux.HandleFunc("GET /mail-accounts/{id}", s.app("newsletters", s.mailAccountPage))
	s.mux.HandleFunc("POST /mail-accounts/{id}", s.app("newsletters", s.saveMailAccount))
	s.mux.HandleFunc("POST /mail-accounts/{id}/delete", s.app("newsletters", s.deleteMailAccount))
	s.mux.HandleFunc("GET /mail-connections/new", s.app("newsletters", s.newMailConnection))
	s.mux.HandleFunc("POST /mail-connections", s.app("newsletters", s.createMailConnection))
	s.mux.HandleFunc("GET /mail-connections/{id}", s.app("newsletters", s.mailConnectionPage))
	s.mux.HandleFunc("POST /mail-connections/{id}", s.app("newsletters", s.saveMailConnection))
	s.mux.HandleFunc("POST /mail-connections/{id}/delete", s.app("newsletters", s.deleteMailConnection))
	s.mux.HandleFunc("GET /newsletters/new", s.app("newsletters", s.newIssue))
	s.mux.HandleFunc("POST /newsletters", s.app("newsletters", s.createIssue))
	s.mux.HandleFunc("POST /newsletters/preview", s.app("newsletters", s.renderPreview))
	s.mux.HandleFunc("GET /newsletters/{id}", s.app("newsletters", s.issuePage))
	s.mux.HandleFunc("POST /newsletters/{id}", s.app("newsletters", s.saveIssue))
	s.mux.HandleFunc("POST /newsletters/{id}/action", s.app("newsletters", s.issueAction))
	s.mux.HandleFunc("GET /newsletters/{id}/preview", s.app("newsletters", s.issuePreview))
	s.mux.HandleFunc("POST /brands/{id}/email_theme", s.app("brands", s.saveEmailTheme))
}

func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		h.ServeHTTP(w, r)
	})
}

func pathUUID(c *reqCtx, p id.Prefix, what string) (uuid.UUID, error) {
	return core.ParseID(p, c.r.PathValue("id"), what)
}

// Home.

type homeData struct {
	Brands   []*model.Brand
	Channels []*model.Channel
	// Steps are getting started's, shown while any is not done; NoMFA
	// asks for two-factor authentication on its own.
	Steps []step
	NoMFA bool
	// What the viewer may see and do besides posts.
	CanReadIssues, CanWriteIssues bool
	// Needs you: what someone has to act on, each linking where.
	CanApprove      bool
	PendingPosts    []*model.Post
	PendingIssues   []*model.Issue
	AttentionPosts  []*model.Post
	AttentionIssues []*model.Issue
	Reauth          []*model.Channel
	Senders         []*model.MailAccount
	Expiring        []*model.APIKey
	// Disabled are webhook endpoints turned off after failing for days.
	Disabled []*model.WebhookEndpoint
	// Coming up: posts and issues in the next week, soonest first.
	Upcoming []upcoming
	// The last week.
	Activity core.Activity
	TopPost  *core.EngagementRow
	// BrandRows is each brand with what it has.
	BrandRows []brandRow
}

// Needs reports whether anything needs the viewer.
func (d homeData) Needs() bool {
	return len(d.PendingPosts)+len(d.PendingIssues)+len(d.AttentionPosts)+len(d.AttentionIssues)+len(d.Reauth)+len(d.Senders)+
		len(d.Expiring)+len(d.Disabled) > 0
}

// StepsOpen reports whether getting started has a step not done.
func (d homeData) StepsOpen() bool {
	for _, st := range d.Steps {
		if !st.Done {
			return true
		}
	}
	return false
}

// upcoming is a post or an issue due within the week.
type upcoming struct {
	At     *time.Time
	Brand  *model.Brand
	Post   *model.Post
	Issue  *model.Issue
	Status string
}

// brandRow is a brand on the overview, with its channel and sender counts.
type brandRow struct {
	Brand    *model.Brand
	Channels int
	Senders  int
}

type step struct {
	Label, Href string
	Done        bool
}

// expiringKeyWindow is how soon a key's expiry puts it on the overview.
const expiringKeyWindow = 14 * 24 * time.Hour

// mergeUpcoming merges posts and issues into one list by time, soonest
// first, with their brands.
func mergeUpcoming(posts []*model.Post, issues []*model.Issue, brands map[uuid.UUID]*model.Brand) []upcoming {
	out := make([]upcoming, 0, len(posts)+len(issues))
	for _, p := range posts {
		out = append(out, upcoming{At: p.PublishAt, Brand: brands[p.BrandID], Post: p, Status: string(p.Status)})
	}
	for _, is := range issues {
		out = append(out, upcoming{At: is.SendAt, Brand: brands[is.BrandID], Issue: is, Status: string(is.Status)})
	}
	slices.SortStableFunc(out, func(a, b upcoming) int {
		switch {
		case a.At == nil && b.At == nil:
			return 0
		case a.At == nil:
			return 1
		case b.At == nil:
			return -1
		}
		return a.At.Compare(*b.At)
	})
	return out
}

func (s *Server) home(c *reqCtx) error {
	ctx, a := c.ctx(), c.actor
	d := homeData{CanApprove: a.Can(core.PermPostsApprove), CanReadIssues: a.Can(core.PermNewslettersRead), CanWriteIssues: a.Can(core.PermNewslettersWrite)}
	var err error
	if d.Brands, err = s.svc.Brands(ctx, a); err != nil {
		return err
	}
	brands := make(map[uuid.UUID]*model.Brand, len(d.Brands))
	for _, b := range d.Brands {
		brands[b.ID] = b
	}
	if d.Channels, err = s.svc.Channels(ctx, a, nil); err != nil {
		return err
	}
	for _, ch := range d.Channels {
		if ch.Status != model.ChannelActive {
			d.Reauth = append(d.Reauth, ch)
		}
	}
	anyPost, _, err := s.svc.Posts(ctx, a, core.PostFilter{}, core.Page{Limit: 1})
	if err != nil {
		return err
	}
	if d.CanApprove {
		if d.PendingPosts, _, err = s.svc.Posts(ctx, a, core.PostFilter{Status: string(model.PostPendingApproval)}, core.Page{Limit: 10}); err != nil {
			return err
		}
	}
	if d.AttentionPosts, err = s.svc.PostsNeedingAttention(ctx, a); err != nil {
		return err
	}
	news := a.Can(core.PermNewslettersRead)
	var senders []*model.MailAccount
	var upIssues []*model.Issue
	if news {
		if d.CanApprove {
			if d.PendingIssues, _, err = s.svc.Issues(ctx, a, core.IssueFilter{Status: model.IssuePendingApproval}, core.Page{Limit: 10}); err != nil {
				return err
			}
		}
		if d.AttentionIssues, err = s.svc.IssuesNeedingAttention(ctx, a); err != nil {
			return err
		}
		if senders, err = s.svc.MailAccounts(ctx, a, nil); err != nil {
			return err
		}
		for _, ma := range senders {
			if ma.Status != model.ConnectionActive {
				d.Senders = append(d.Senders, ma)
			}
		}
		if upIssues, err = s.svc.UpcomingIssues(ctx, a); err != nil {
			return err
		}
	}
	keys := 0
	if a.Can(core.PermKeysWrite) {
		ks, err := s.svc.APIKeysInMode(ctx, a)
		if err != nil {
			return err
		}
		soon := s.svc.Now().Add(expiringKeyWindow)
		for _, k := range ks {
			if !k.Active(s.svc.Now()) {
				continue
			}
			keys++
			if k.ExpiresAt != nil && k.ExpiresAt.Before(soon) {
				d.Expiring = append(d.Expiring, k)
			}
		}
	}
	if a.Can(core.PermWebhooksRead) {
		eps, err := s.svc.Endpoints(ctx, a)
		if err != nil {
			return err
		}
		for _, e := range eps {
			if e.Status == model.EndpointDisabled && e.DisabledReason != "" {
				d.Disabled = append(d.Disabled, e)
			}
		}
	}
	upPosts, err := s.svc.UpcomingPosts(ctx, a)
	if err != nil {
		return err
	}
	d.Upcoming = mergeUpcoming(upPosts, upIssues, brands)
	if d.Activity, err = s.svc.RecentActivity(ctx, a); err != nil {
		return err
	}
	now := s.svc.Now()
	if top, err := s.svc.EngagementSummary(ctx, a, core.EngagementFilter{Since: now.Add(-core.OverviewRecent), Until: now, Limit: 1}); err != nil {
		return err
	} else if len(top) > 0 && top[0].ID != nil {
		d.TopPost = &top[0]
	}
	for _, b := range d.Brands {
		row := brandRow{Brand: b}
		for _, ch := range d.Channels {
			if ch.BrandID == b.ID {
				row.Channels++
			}
		}
		for _, ma := range senders {
			if ma.BrandID == b.ID {
				row.Senders++
			}
		}
		d.BrandRows = append(d.BrandRows, row)
	}
	mode := "test"
	if a.Livemode {
		mode = "live"
	}
	d.Steps = []step{
		{"Create a brand", "/brands/new", len(d.Brands) > 0},
		{"Connect a " + mode + "-mode channel", "/channels/new", len(d.Channels) > 0},
		{"Create a " + mode + " API key", "/keys/new", keys > 0 || !a.Can(core.PermKeysWrite)},
		{"Publish your first post", "/posts/new", len(anyPost) > 0},
	}
	d.NoMFA = !c.user.SecondFactor()
	return s.page(c, "home", "home", "Overview", d)
}

// Posts.

type postsData struct {
	Posts  []*model.Post
	Brands []*model.Brand
	// The filters, as the URL has them.
	Status, Brand, Query string
	Counts               map[model.PostStatus]int
	Statuses             []model.PostStatus
	// Total and CountLabels are the counts as shown: past
	// core.PostCountCap posts, "1000+", and each status's count a floor.
	Total       string
	CountLabels map[model.PostStatus]string
	// Older and Newer are the neighboring pages' URLs, if any.
	Older, Newer string
}

// countLabels shows status counts: as they are, or, past
// core.PostCountCap posts in all, as floors ("12+") under a total of
// "1000+", since then only the newest posts were counted.
func countLabels[S ~string](counts map[S]int) (string, map[S]string) {
	total := 0
	for _, n := range counts {
		total += n
	}
	over := total > core.PostCountCap
	labels := make(map[S]string, len(counts))
	for st, n := range counts {
		labels[st] = strconv.Itoa(min(n, core.PostCountCap))
		if over {
			labels[st] += "+"
		}
	}
	if over {
		return strconv.Itoa(core.PostCountCap) + "+", labels
	}
	return strconv.Itoa(total), labels
}

// link is the posts page's URL with these filters and a page cursor.
func (d *postsData) link(status, cursor, ref string) string {
	v := url.Values{}
	for k, val := range map[string]string{"status": status, "brand": d.Brand, "q": d.Query, cursor: ref} {
		if k != "" && val != "" {
			v.Set(k, val)
		}
	}
	if len(v) == 0 {
		return "/posts"
	}
	return "/posts?" + v.Encode()
}

// StatusLink is the URL for a status filter, keeping the others.
func (d *postsData) StatusLink(status string) string { return d.link(status, "", "") }

// postsPageSize is how many posts the list shows at once.
const postsPageSize = 25

// posts lists posts, filtered by the URL (status, brand, text) and paged
// by cursor, all in the database.
func (s *Server) posts(c *reqCtx) error {
	q := c.r.URL.Query()
	d := &postsData{Status: q.Get("status"), Brand: q.Get("brand"), Query: strings.TrimSpace(q.Get("q")),
		Statuses: []model.PostStatus{model.PostPendingApproval, model.PostScheduled, model.PostPublishing, model.PostPublished,
			model.PostPartiallyPublished, model.PostFailed, model.PostCanceled, model.PostRejected}}
	f := core.PostFilter{Status: d.Status, Query: d.Query}
	var err error
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return err
	}
	if d.Brand != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, d.Brand)
		if err != nil {
			return err
		}
		f.BrandID = &b.ID
	}
	pg := core.Page{Limit: postsPageSize}
	if u, err := id.Parse(id.Post, q.Get("starting_after")); err == nil {
		pg.StartingAfter = u
	} else if u, err := id.Parse(id.Post, q.Get("ending_before")); err == nil {
		pg.EndingBefore = u
	}
	posts, more, err := s.svc.Posts(c.ctx(), c.actor, f, pg)
	if err != nil {
		return err
	}
	d.Posts = posts
	if len(posts) > 0 {
		first, last := id.Format(id.Post, posts[0].ID), id.Format(id.Post, posts[len(posts)-1].ID)
		backward := pg.EndingBefore != uuid.Nil
		if backward && more || !backward && pg.StartingAfter != uuid.Nil {
			d.Newer = d.link(d.Status, "ending_before", first)
		}
		if backward || more {
			d.Older = d.link(d.Status, "starting_after", last)
		}
	}
	if d.Counts, err = s.svc.PostStatusCounts(c.ctx(), c.actor, f); err != nil {
		return err
	}
	d.Total, d.CountLabels = countLabels(d.Counts)
	return s.page(c, "posts", "posts", "Posts", d)
}

type newPostData struct {
	Brands     []*model.Brand
	Channels   []*model.Channel
	Templates  []*model.Template
	Form       map[string]string
	Chosen     []string
	Renditions []core.Rendition
	// Media are the images attached so far: a preview or an error keeps
	// them, since a browser forgets the files it sent.
	Media []*model.Media
}

func (s *Server) newPostData(c *reqCtx) (*newPostData, error) {
	d := &newPostData{Form: map[string]string{"publish": "now", "mode": "content"}}
	var err error
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	if d.Channels, err = s.svc.Channels(c.ctx(), c.actor, nil); err != nil {
		return nil, err
	}
	if d.Templates, err = s.svc.Templates(c.ctx(), c.actor, nil); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *Server) newPost(c *reqCtx) error {
	d, err := s.newPostData(c)
	if err != nil {
		return err
	}
	if t := c.r.URL.Query().Get("template"); t != "" {
		d.Form["mode"], d.Form["template"] = "template", t
	}
	return s.page(c, "post_new", "posts", "New post", d)
}

func (s *Server) createPost(c *reqCtx) error {
	d, err := s.newPostData(c)
	if err != nil {
		return err
	}
	// fail shows the form again with a problem.
	fail := func(err error) error { return s.formErr(c, "post_new", "posts", "New post", d, err) }
	f := c.r.PostForm
	for _, k := range []string{"brand", "mode", "body", "template", "data", "publish", "publish_at", "fit", "new_alt"} {
		d.Form[k] = f.Get(k)
	}
	d.Chosen = f["channels"]
	in := core.PostInput{PublishAt: f.Get("publish")}
	brandRef := f.Get("brand")
	var tplBrand uuid.UUID
	if d.Form["mode"] == "template" {
		tid, err := id.Parse(id.Template, f.Get("template"))
		if err != nil {
			return fail(apperr.Invalid("template_required", "template", "Choose a template."))
		}
		t, _, err := s.svc.Template(c.ctx(), c.actor, tid, 0)
		if err != nil {
			return fail(err)
		}
		in.Template, tplBrand = id.Format(id.Template, t.ID), t.BrandID
		in.Data = json.RawMessage(strings.TrimSpace(f.Get("data")))
		if len(in.Data) == 0 {
			in.Data = json.RawMessage("{}")
		}
	} else {
		in.Content = &model.Content{Body: f.Get("body")}
		if fit := platform.Fit(f.Get("fit")); fit == platform.FitThread || fit == platform.FitTruncate {
			in.Content.Fit = map[platform.Provider]platform.Fit{}
			for _, p := range platform.Emulable() {
				in.Content.Fit[p] = fit
			}
		}
	}
	if tplBrand != uuid.Nil {
		in.BrandID = tplBrand
	} else {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, brandRef)
		if err != nil {
			return fail(chooseBrand(err))
		}
		in.BrandID = b.ID
	}
	for _, ref := range d.Chosen {
		if u, err := id.Parse(id.Channel, ref); err == nil {
			in.Channels = append(in.Channels, u)
		}
	}
	if err := s.postFormMedia(c, d, in.BrandID); err != nil {
		return fail(err)
	}
	for _, m := range d.Media {
		in.Media = append(in.Media, m.ID)
	}
	if in.PublishAt == "at" {
		b, err := s.optionalBrand(c, in.BrandID)
		if err != nil {
			return err
		}
		at, err := brandTime(b, f.Get("publish_at"), "publish_at")
		if err != nil {
			return fail(err)
		}
		in.PublishAt = at
	}
	if f.Get("action") == "preview" {
		renders, err := s.svc.PreviewPost(c.ctx(), c.actor, in)
		if err != nil {
			return fail(err)
		}
		d.Renditions = renders
		return s.page(c, "post_new", "posts", "New post", d)
	}
	p, err := s.svc.CreatePost(c.ctx(), c.actor, in)
	if err != nil {
		return fail(err)
	}
	return redirect(c, "/posts/"+id.Format(id.Post, p.ID), "Post scheduled.")
}

// postFormMedia gathers the post form's images into d.Media: those
// attached before (with any alt text edits, less any removed), then new
// uploads, stored for brandID.
func (s *Server) postFormMedia(c *reqCtx, d *newPostData, brandID uuid.UUID) error {
	f := c.r.PostForm
	removed := f["remove_media"]
	for _, ref := range f["media"] {
		mid, err := id.Parse(id.Media, ref)
		if err != nil || slices.Contains(removed, ref) {
			continue
		}
		m, err := s.svc.Media(c.ctx(), c.actor, mid)
		if err != nil {
			continue // deleted meanwhile
		}
		if alt, ok := f["alt_"+ref]; ok && strings.TrimSpace(alt[0]) != m.Alt {
			if m, err = s.svc.UpdateMedia(c.ctx(), c.actor, mid, core.MediaUpdate{Alt: &alt[0]}); err != nil {
				return err
			}
		}
		d.Media = append(d.Media, m)
	}
	if c.r.MultipartForm == nil {
		return nil
	}
	for _, fh := range c.r.MultipartForm.File["images"] {
		if fh.Size == 0 {
			continue // the file input, left empty
		}
		data, err := readFile(fh)
		if err != nil {
			return err
		}
		m, err := s.svc.CreateMedia(c.ctx(), c.actor, core.MediaInput{BrandID: brandID, Data: data, Filename: fh.Filename, Alt: f.Get("new_alt")})
		if err != nil {
			return err
		}
		d.Media = append(d.Media, m)
	}
	if ref := strings.TrimSpace(f.Get("media_url")); ref != "" {
		m, err := s.svc.ImportMedia(c.ctx(), c.actor, brandID, ref, f.Get("new_alt"), false)
		if err != nil {
			d.Form["media_url"] = ref
			return err
		}
		d.Media = append(d.Media, m)
	}
	d.Form["new_alt"], d.Form["media_url"] = "", ""
	return nil
}

func readFile(fh *multipart.FileHeader) ([]byte, error) {
	if fh.Size > media.MaxBytes {
		return nil, apperr.Invalid("media_too_large", "images", "%s is larger than %d MiB.", fh.Filename, media.MaxBytes>>20)
	}
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, media.MaxBytes+1))
}

// mediaFile serves an image to members, for thumbnails.
func (s *Server) mediaFile(c *reqCtx) error {
	mid, err := pathUUID(c, id.Media, "media")
	if err != nil {
		return err
	}
	m, rc, err := s.svc.MediaContent(c.ctx(), c.actor, mid)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	h := c.w.Header()
	h.Set("Content-Type", m.ContentType)
	h.Set("Content-Length", strconv.FormatInt(m.Size, 10))
	h.Set("Cache-Control", "private, max-age=86400, immutable") // the file never changes
	h.Set("Content-Disposition", "inline")
	_, _ = io.Copy(c.w, rc)
	return nil
}

type performanceData struct {
	Brands    []*model.Brand
	Brand     string
	Days      int
	Since     time.Time
	Posts     []core.EngagementRow
	Channels  []core.EngagementRow
	Templates []core.EngagementRow
	// Web analytics (ADR 0025): signups by post, the brands' sources, and
	// what connecting one takes.
	Signups    *core.AnalyticsSummary
	Sources    []*model.AnalyticsSource
	Providers  []core.AnalyticsProviderInfo
	Provider   *core.AnalyticsProviderInfo
	CanConnect bool
	// Tagging is whether any brand tags its links (UTM domains set).
	Tagging bool
	Values  map[string]string
}

// performance ranks posts, channels and templates by engagement over the
// last days (ADR 0018), and posts by the signups they brought (ADR 0025).
func (s *Server) performance(c *reqCtx) error {
	d, err := s.performanceData(c)
	if err != nil {
		return err
	}
	return s.page(c, "performance", "performance", "Performance", d)
}

func (s *Server) performanceData(c *reqCtx) (*performanceData, error) {
	q := c.r.URL.Query()
	d := &performanceData{Days: 30, Brand: q.Get("brand"), Values: map[string]string{}, CanConnect: c.actor.Can(core.PermBrandsWrite),
		Providers: s.svc.AnalyticsProviders(c.actor.Livemode)}
	for i := range d.Providers {
		if string(d.Providers[i].Provider) == q.Get("provider") || d.Provider == nil {
			d.Provider = &d.Providers[i]
		}
	}
	if n, err := strconv.Atoi(q.Get("days")); err == nil && n >= 1 && n <= 365 {
		d.Days = n
	}
	var err error
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	for _, b := range d.Brands {
		d.Tagging = d.Tagging || len(b.UTMDomains) > 0
	}
	now := time.Now()
	d.Since = now.Add(-time.Duration(d.Days) * 24 * time.Hour)
	f := core.EngagementFilter{Since: d.Since, Until: now}
	if d.Brand != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, d.Brand)
		if err != nil {
			return nil, err
		}
		f.BrandID = &b.ID
	}
	for group, dst := range map[core.EngagementGroup]*[]core.EngagementRow{
		core.GroupByPost: &d.Posts, core.GroupByChannel: &d.Channels, core.GroupByTemplate: &d.Templates,
	} {
		f.GroupBy = group
		if *dst, err = s.svc.EngagementSummary(c.ctx(), c.actor, f); err != nil {
			return nil, err
		}
	}
	if d.Sources, err = s.svc.AnalyticsSources(c.ctx(), c.actor, f.BrandID); err != nil {
		return nil, err
	}
	until := ads.Date(now, time.UTC)
	if d.Signups, err = s.svc.AnalyticsSummary(c.ctx(), c.actor, core.AnalyticsFilter{GroupBy: core.AnalyticsByPost, BrandID: f.BrandID,
		Since: until.AddDate(0, 0, -(d.Days - 1)), Until: until, Limit: 20}); err != nil {
		return nil, err
	}
	return d, nil
}

// newAnalytics is the form for connecting a site's web analytics, from
// ?provider= if given.
func (s *Server) newAnalytics(c *reqCtx) error {
	d, err := s.performanceData(c)
	if err != nil {
		return err
	}
	if !d.CanConnect {
		return apperr.Forbidden("Your role cannot connect web analytics.")
	}
	return s.page(c, "analytics_new", "performance", "Connect a site", d)
}

func (s *Server) connectAnalytics(c *reqCtx) error {
	f := c.r.PostForm
	in := core.AnalyticsSourceInput{Provider: analytics.Provider(f.Get("provider")), Goals: strings.Split(f.Get("goals"), ",")}
	var values map[string]string
	for _, p := range s.svc.AnalyticsProviders(c.actor.Livemode) {
		if p.Provider == in.Provider {
			in.Fields, values = providerFields(f, p.Fields)
		}
	}
	// The page's data is loaded only to show the form again.
	fail := func(err error) error {
		d, derr := s.performanceData(c)
		if derr != nil {
			return derr
		}
		maps.Copy(d.Values, values)
		d.Values["goals"] = f.Get("goals")
		for i := range d.Providers {
			if d.Providers[i].Provider == in.Provider {
				d.Provider = &d.Providers[i]
			}
		}
		return s.formErr(c, "analytics_new", "performance", "Connect a site", d, err)
	}
	b, err := s.svc.ResolveBrand(c.ctx(), c.actor, f.Get("brand"))
	if err != nil {
		return fail(chooseBrand(err))
	}
	in.BrandID = b.ID
	src, err := s.svc.ConnectAnalyticsSource(c.ctx(), c.actor, in)
	if err != nil {
		return fail(err)
	}
	return redirect(c, "/performance", "Connected "+src.Name+". Its visits and signups are read within a few minutes, then daily.")
}

func (s *Server) deleteAnalytics(c *reqCtx) error {
	sid, err := pathUUID(c, id.AnalyticsSource, "analytics source")
	if err != nil {
		return err
	}
	if err := s.svc.DeleteAnalyticsSource(c.ctx(), c.actor, sid); err != nil {
		return err
	}
	return redirect(c, "/performance", "Disconnected.")
}

type postDetailData struct {
	Post       *model.Post
	View       core.PostView
	Brand      *model.Brand
	Attempts   map[uuid.UUID][]model.Attempt
	JSON       string
	CanApprove bool
	// CanMove shows the move form: the time it has (MoveAt, in the brand's
	// zone), and the posts it can swap with.
	CanMove  bool
	Move     string
	MoveAt   string
	Swap     string
	SwapWith []*model.Post
	// Who made and who reviewed the post: a member or an API key, nil
	// when they are gone (a member who left the org).
	Creator  *actorRef
	Reviewer *actorRef
	// Stuck are the targets waiting on a person: failed, or unsure whether
	// they published.
	Stuck []model.Target
}

// actorRef names a member or an API key and links to its page.
type actorRef struct {
	Label string
	Href  string
	Key   bool
}

// whoIs describes the member or key behind an action; a member who has
// left, or a key outside the viewer's reach, is named without a link.
func (s *Server) whoIs(c *reqCtx, user, key *uuid.UUID) *actorRef {
	switch {
	case user != nil:
		ref := &actorRef{Label: "a former member"}
		if m, err := s.svc.Member(c.ctx(), c.actor, *user); err == nil {
			ref.Label, ref.Href = m.UserEmail, "/org/members/"+id.Format(id.User, *user)
			if m.UserName != "" {
				ref.Label = m.UserName
			}
		}
		return ref
	case key != nil:
		ref := &actorRef{Label: "an API key", Key: true}
		if k, err := s.svc.APIKey(c.ctx(), c.actor, *key); err == nil {
			ref.Label, ref.Href = k.Name, "/keys/"+id.Format(id.APIKey, *key)
		}
		return ref
	}
	return nil
}

// brandTime reads a datetime-local value in the brand's time zone.
func brandTime(b *model.Brand, v, param string) (string, error) {
	t, err := time.Parse("2006-01-02T15:04", v)
	if err != nil {
		return "", apperr.Invalid("publish_at_invalid", param, "Pick a date and time.")
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, brandLoc(b)).Format(time.RFC3339), nil
}

func (s *Server) postDetail(c *reqCtx) error {
	pid, err := pathUUID(c, id.Post, "post")
	if err != nil {
		return err
	}
	d, err := s.loadPostDetail(c, pid)
	if err != nil {
		return err
	}
	return s.page(c, "post_detail", "posts", "Post", d)
}

func (s *Server) loadPostDetail(c *reqCtx, pid uuid.UUID) (*postDetailData, error) {
	p, err := s.svc.Post(c.ctx(), c.actor, pid)
	if err != nil {
		return nil, err
	}
	d := &postDetailData{Post: p, View: core.ViewPost(p), Attempts: map[uuid.UUID][]model.Attempt{}, CanApprove: c.actor.Can(core.PermPostsApprove),
		Move: "at"}
	if d.Brand, err = s.optionalBrand(c, p.BrandID); err != nil {
		return nil, err
	}
	d.Creator = s.whoIs(c, p.CreatedByUser, p.CreatedByKey)
	d.Reviewer = s.whoIs(c, p.ReviewedBy, p.ReviewedByKey)
	for _, t := range p.Targets {
		if d.Attempts[t.ID], err = s.svc.Attempts(c.ctx(), c.actor, t.ID); err != nil {
			return nil, err
		}
		if t.Status == model.TargetFailed || t.Status == model.TargetNeedsAttention {
			d.Stuck = append(d.Stuck, t)
		}
	}
	b, _ := json.MarshalIndent(d.View, "", "  ")
	d.JSON = string(b)
	if d.CanMove = movable(p) && c.actor.Can(core.PermPostsWrite); d.CanMove {
		if p.PublishAt != nil && d.Brand != nil {
			d.MoveAt = p.PublishAt.In(brandLoc(d.Brand)).Format("2006-01-02T15:04")
		}
		if d.SwapWith, err = s.swapCandidates(c, p); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// movable reports whether a post can still be moved (ADR 0022).
func movable(p *model.Post) bool {
	if p.Status != model.PostScheduled && p.Status != model.PostPendingApproval {
		return false
	}
	for _, t := range p.Targets {
		if t.Attempts > 0 {
			return false
		}
	}
	return true
}

// chooseBrand turns a brand a form could not resolve into its "Choose a
// brand." problem. A fault, such as the database being down, stays as it
// is, so the page answers 503 instead of blaming the person's choice.
func chooseBrand(err error) error {
	switch apperr.As(err).Kind {
	case apperr.KindNotFound, apperr.KindInvalid:
		return apperr.Invalid("brand_required", "brand", "Choose a brand.")
	}
	return err
}

// optionalBrand loads a brand a page only shows or takes a time zone from:
// one that is gone is nil, and any other error is returned.
func (s *Server) optionalBrand(c *reqCtx, brandID uuid.UUID) (*model.Brand, error) {
	b, err := s.svc.Brand(c.ctx(), c.actor, brandID)
	if apperr.As(err).Kind == apperr.KindNotFound {
		return nil, nil
	}
	return b, err
}

// brandLoc is the brand's time zone: UTC when it has none, an unknown one,
// or there is no brand.
func brandLoc(b *model.Brand) *time.Location {
	if b == nil {
		return time.UTC
	}
	if l, err := time.LoadLocation(b.Timezone); err == nil {
		return l
	}
	return time.UTC
}

// swapCandidates are the brand's other movable posts with a time, soonest
// first.
func (s *Server) swapCandidates(c *reqCtx, p *model.Post) ([]*model.Post, error) {
	var out []*model.Post
	if p.PublishAt == nil {
		return nil, nil
	}
	for _, status := range []model.PostStatus{model.PostScheduled, model.PostPendingApproval} {
		posts, _, err := s.svc.Posts(c.ctx(), c.actor, core.PostFilter{BrandID: &p.BrandID, Status: string(status)}, core.Page{Limit: 100})
		if err != nil {
			return nil, err
		}
		for _, o := range posts {
			if o.ID != p.ID && o.PublishAt != nil && movable(o) {
				out = append(out, o)
			}
		}
	}
	slices.SortFunc(out, func(a, b *model.Post) int { return a.PublishAt.Compare(*b.PublishAt) })
	return out, nil
}

func (s *Server) movePost(c *reqCtx) error {
	pid, err := pathUUID(c, id.Post, "post")
	if err != nil {
		return err
	}
	f := c.r.PostForm
	in := core.RescheduleInput{PublishAt: f.Get("move")}
	p, err := s.svc.Post(c.ctx(), c.actor, pid)
	if err != nil {
		return err
	}
	switch in.PublishAt {
	case "at":
		var b *model.Brand
		if b, err = s.optionalBrand(c, p.BrandID); err != nil {
			return err
		}
		in.PublishAt, err = brandTime(b, f.Get("move_at"), "move_at")
	case "swap":
		in.PublishAt = ""
		var other uuid.UUID
		if other, err = id.Parse(id.Post, f.Get("swap_with")); err != nil {
			err = apperr.Invalid("swap_with_required", "swap_with", "Choose a post to swap with.")
		}
		in.SwapWith = &other
	}
	if err == nil {
		_, err = s.svc.ReschedulePost(c.ctx(), c.actor, pid, in)
	}
	if err != nil {
		d, derr := s.loadPostDetail(c, pid)
		if derr != nil {
			return derr
		}
		d.Move, d.MoveAt, d.Swap = f.Get("move"), f.Get("move_at"), f.Get("swap_with")
		return s.formErr(c, "post_detail", "posts", "Post", d, err)
	}
	return redirect(c, "/posts/"+c.r.PathValue("id"), "Moved.")
}

func (s *Server) cancelPost(c *reqCtx) error {
	pid, err := pathUUID(c, id.Post, "post")
	if err != nil {
		return err
	}
	if _, err := s.svc.CancelPost(c.ctx(), c.actor, pid); err != nil {
		return err
	}
	return redirect(c, "/posts/"+c.r.PathValue("id"), "Canceled.")
}

func (s *Server) reviewPost(c *reqCtx) error {
	pid, err := pathUUID(c, id.Post, "post")
	if err != nil {
		return err
	}
	approve := c.r.PostFormValue("decision") == "approve"
	if _, err := s.svc.ReviewPost(c.ctx(), c.actor, pid, approve, c.r.PostFormValue("note")); err != nil {
		return err
	}
	msg := "Rejected."
	if approve {
		msg = "Approved; it will publish on schedule."
	}
	return redirect(c, "/posts/"+c.r.PathValue("id"), msg)
}

func (s *Server) retryTarget(c *reqCtx) error {
	tid, err := pathUUID(c, id.Target, "post target")
	if err != nil {
		return err
	}
	p, err := s.svc.RetryTarget(c.ctx(), c.actor, tid)
	if err != nil {
		return err
	}
	return redirect(c, "/posts/"+id.Format(id.Post, p.ID), "Queued again.")
}

func (s *Server) markPublished(c *reqCtx) error {
	tid, err := pathUUID(c, id.Target, "post target")
	if err != nil {
		return err
	}
	p, err := s.svc.MarkTargetPublished(c.ctx(), c.actor, tid, c.r.PostFormValue("permalink"))
	if err != nil {
		return err
	}
	return redirect(c, "/posts/"+id.Format(id.Post, p.ID), "Marked published.")
}

func (s *Server) sandboxPost(c *reqCtx) error {
	t, err := s.svc.SandboxTarget(c.ctx(), c.actor, c.r.PathValue("id"))
	if err != nil {
		return err
	}
	p, err := s.svc.Post(c.ctx(), c.actor, t.PostID)
	if err != nil {
		return err
	}
	return s.page(c, "sandbox", "posts", "Sandbox post", struct {
		*model.Target
		Media []*model.Media
	}{t, p.Media})
}

// Templates.

type templatesData struct {
	Templates []*model.Template
	Brands    map[uuid.UUID]string
	// BrandList, Brand, Kind and Query are the filter's choices and values;
	// Total is how many templates there are before filtering.
	BrandList []*model.Brand
	Brand     string
	Kind      string
	Query     string
	Total     int
}

// filterTemplates keeps the templates of brand (an ID, or every brand when
// nil) and kind ("" for both) whose key or name contains q, ignoring case,
// sorted by brand name, then key. An org's templates are few, so the page
// filters the whole list rather than asking the store.
func filterTemplates(ts []*model.Template, names map[uuid.UUID]string, brand *uuid.UUID, kind, q string) []*model.Template {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]*model.Template, 0, len(ts))
	for _, t := range ts {
		switch {
		case brand != nil && t.BrandID != *brand:
		case kind != "" && string(t.Kind) != kind:
		case q != "" && !strings.Contains(strings.ToLower(t.Key), q) && !strings.Contains(strings.ToLower(t.Name), q):
		default:
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b *model.Template) int {
		if c := strings.Compare(strings.ToLower(names[a.BrandID]), strings.ToLower(names[b.BrandID])); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

func (s *Server) brandNames(c *reqCtx) (map[uuid.UUID]string, []*model.Brand, error) {
	bs, err := s.svc.Brands(c.ctx(), c.actor)
	if err != nil {
		return nil, nil, err
	}
	names := map[uuid.UUID]string{}
	for _, b := range bs {
		names[b.ID] = b.Name
	}
	return names, bs, nil
}

func (s *Server) templates(c *reqCtx) error {
	ts, err := s.svc.Templates(c.ctx(), c.actor, nil)
	if err != nil {
		return err
	}
	names, brands, err := s.brandNames(c)
	if err != nil {
		return err
	}
	q := c.r.URL.Query()
	d := templatesData{Brands: names, BrandList: brands, Brand: q.Get("brand"), Kind: q.Get("kind"), Query: q.Get("q"), Total: len(ts)}
	if d.Kind != string(model.TemplatePost) && d.Kind != string(model.TemplateNewsletter) {
		d.Kind = ""
	}
	var brand *uuid.UUID
	if d.Brand != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, d.Brand)
		if err != nil {
			return err
		}
		brand = &b.ID
	}
	d.Templates = filterTemplates(ts, names, brand, d.Kind, d.Query)
	return s.page(c, "templates", "templates", "Templates", d)
}

type templateForm struct {
	Template *model.Template
	Version  *model.TemplateVersion
	Brands   []*model.Brand
	Brand    string
	Key      string
	Name     string
	Approval string
	// Kind is "post" or "newsletter"; a newsletter template has Subject
	// and PreviewText and no per-platform bodies (ADR 0024 phase 2).
	Kind        string
	Subject     string
	PreviewText string
	Body        string
	Variables   string
	Example     string
	Overrides   map[string]string
	Fit         map[string]string
	Providers   []platformChoice
	// DefaultPreview is the platforms previewed before the person picks:
	// the brand's channels in this mode, or defaultPreview. The editor's
	// script takes it from the page (data-default-platforms).
	DefaultPreview string
	CanApprove     bool
}

// defaultPreview is the platforms previewed for a brand with no channels.
const defaultPreview = "x,facebook,instagram"

// platformChoice is a platform in the editor's tabs and preview chips.
type platformChoice struct {
	Provider platform.Provider
	Name     string
	Limit    int
	Counting string
	Threads  bool
}

var platformChoices = func() []platformChoice {
	var out []platformChoice
	for _, p := range platform.Emulable() {
		r, _ := platform.RulesFor(p)
		out = append(out, platformChoice{Provider: p, Name: r.Name, Limit: r.MaxLength, Counting: countingLabel(r.Counting), Threads: r.Threads})
	}
	return out
}()

// countingLabel says in plain words how a platform measures length.
func countingLabel(c platform.Counting) string {
	switch c {
	case platform.CountXWeighted:
		return "weighted characters (links count as 23, emoji and CJK as 2)"
	case platform.CountMastodon:
		return "characters (links count as 23)"
	}
	return "characters"
}

var starterBody = "New: {{.name}}\n{{.url}}\n\n{{hashtags .tags}}"

const starterVariables = `{
  "type": "object",
  "required": ["name", "url"],
  "properties": {
    "name": {"type": "string"},
    "url": {"type": "string"},
    "tags": {"type": "array", "items": {"type": "string"}}
  }
}`

const starterExample = `{"name": "Atlas build", "url": "https://example.com/builds/1", "tags": ["Wi-Fi 6", "launch day"]}`

// A newsletter template's starting point: a list of items from the
// product's data, each title made plain text with md.
const (
	starterIssueSubject = `{{len .items}} new {{plural (len .items) "build" "builds"}} this week`
	starterIssuePreview = `Starting with {{(index .items 0).name}}`
	starterIssueBody    = "# This week's builds\n{{range .items}}\n## {{md .name}}\n{{with .summary}}\n{{md .}}\n{{end}}\n[See the build]({{.url}}){{end}}"
	starterIssueVars    = `{
  "type": "object",
  "required": ["items"],
  "properties": {
    "items": {
      "type": "array",
      "minItems": 1,
      "items": {
        "type": "object",
        "required": ["name", "url"],
        "properties": {
          "name": {"type": "string"},
          "summary": {"type": "string"},
          "url": {"type": "string"}
        }
      }
    }
  }
}`
	starterIssueExample = `{"items": [{"name": "Atlas build", "summary": "A light build for long days.", "url": "https://example.com/builds/1"}]}`
)

// withChoices fills what every render of the editor needs.
func (s *Server) withChoices(c *reqCtx, f *templateForm, brandID uuid.UUID) {
	f.Providers, f.CanApprove = platformChoices, c.actor.Can(core.PermPostsApprove)
	if f.Overrides == nil {
		f.Overrides = map[string]string{}
	}
	if f.Fit == nil {
		f.Fit = map[string]string{}
	}
	if f.Approval == "" {
		f.Approval = string(model.TemplateApprovalInherit)
	}
	f.DefaultPreview = defaultPreview
	if brandID == uuid.Nil && len(f.Brands) > 0 {
		brandID = f.Brands[0].ID
	}
	if brandID == uuid.Nil {
		return
	}
	chs, err := s.svc.Channels(c.ctx(), c.actor, &brandID)
	if err != nil {
		return
	}
	var ps []string
	for _, ch := range chs {
		if p := string(ch.RulesProvider()); !slices.Contains(ps, p) {
			ps = append(ps, p)
		}
	}
	if len(ps) > 0 {
		f.DefaultPreview = strings.Join(ps, ",")
	}
}

func (s *Server) newTemplate(c *reqCtx) error {
	_, bs, err := s.brandNames(c)
	if err != nil {
		return err
	}
	f := templateForm{Brands: bs, Kind: string(model.TemplatePost), Body: starterBody, Variables: starterVariables, Example: starterExample}
	if c.r.URL.Query().Get("kind") == string(model.TemplateNewsletter) {
		f = templateForm{Brands: bs, Kind: string(model.TemplateNewsletter), Subject: starterIssueSubject, PreviewText: starterIssuePreview,
			Body: starterIssueBody, Variables: starterIssueVars, Example: starterIssueExample}
	}
	s.withChoices(c, &f, uuid.Nil)
	return s.page(c, "template_edit", "templates", "New template", f)
}

func (s *Server) templateFromForm(c *reqCtx, f *templateForm) (tmpl.Source, error) {
	r := c.r
	f.Brand, f.Key, f.Name, f.Body = r.PostFormValue("brand"), r.PostFormValue("key"), r.PostFormValue("name"), r.PostFormValue("body")
	f.Variables, f.Example, f.Approval = r.PostFormValue("variables"), r.PostFormValue("example"), r.PostFormValue("approval")
	if f.Template != nil {
		f.Kind = string(f.Template.Kind)
	} else if f.Kind = r.PostFormValue("kind"); f.Kind == "" {
		f.Kind = string(model.TemplatePost)
	}
	f.Overrides, f.Fit = map[string]string{}, map[string]string{}
	src := tmpl.Source{Body: f.Body, Overrides: map[platform.Provider]string{}, Fit: map[platform.Provider]platform.Fit{}}
	if f.Kind == string(model.TemplateNewsletter) {
		f.Subject, f.PreviewText = r.PostFormValue("subject"), r.PostFormValue("preview_text")
		src.Subject, src.PreviewText, src.Overrides, src.Fit = f.Subject, f.PreviewText, nil, nil
	}
	for _, p := range platform.Emulable() {
		if src.Overrides == nil {
			break
		}
		if o := strings.TrimSpace(r.PostFormValue("override_" + string(p))); o != "" {
			f.Overrides[string(p)], src.Overrides[p] = o, o
		}
		if fit := r.PostFormValue("fit_" + string(p)); fit != "" && fit != "error" {
			f.Fit[string(p)], src.Fit[p] = fit, platform.Fit(fit)
		}
	}
	if v := strings.TrimSpace(f.Variables); v != "" {
		if !json.Valid([]byte(v)) {
			return src, apperr.Invalid("variables_invalid", "variables", "The variables schema is not valid JSON.")
		}
		src.Variables = json.RawMessage(v)
	}
	if ex := strings.TrimSpace(f.Example); ex != "" {
		if !json.Valid([]byte(ex)) {
			return src, apperr.Invalid("example_invalid", "example", "The example data is not valid JSON.")
		}
		src.Examples = []json.RawMessage{json.RawMessage(ex)}
	}
	return src, nil
}

func (s *Server) createTemplate(c *reqCtx) error {
	_, bs, err := s.brandNames(c)
	if err != nil {
		return err
	}
	f := templateForm{Brands: bs}
	src, err := s.templateFromForm(c, &f)
	brandID := uuid.Nil
	if b, berr := s.svc.ResolveBrand(c.ctx(), c.actor, f.Brand); berr == nil {
		brandID = b.ID
	}
	s.withChoices(c, &f, brandID)
	if err != nil {
		return s.formErr(c, "template_edit", "templates", "New template", f, err)
	}
	if brandID == uuid.Nil {
		return s.formErr(c, "template_edit", "templates", "New template", f, apperr.Invalid("brand_required", "brand", "Choose a brand."))
	}
	t, _, err := s.svc.CreateTemplate(c.ctx(), c.actor, core.TemplateInput{BrandID: brandID, Key: f.Key, Name: f.Name,
		Kind: model.TemplateKind(f.Kind), Approval: model.TemplateApproval(f.Approval), Source: src})
	if err != nil {
		return s.formErr(c, "template_edit", "templates", "New template", f, err)
	}
	return redirect(c, "/templates/"+id.Format(id.Template, t.ID), "Template created (version 1).")
}

func (s *Server) templateDetail(c *reqCtx) error {
	tid, err := pathUUID(c, id.Template, "template")
	if err != nil {
		return err
	}
	version, _ := strconv.Atoi(c.r.URL.Query().Get("version"))
	t, v, err := s.svc.Template(c.ctx(), c.actor, tid, version)
	if err != nil {
		return err
	}
	f := templateForm{Template: t, Version: v, Key: t.Key, Name: t.Name, Approval: string(t.Approval), Kind: string(t.Kind),
		Subject: v.Subject, PreviewText: v.PreviewText, Body: v.Body}
	if len(v.Variables) > 0 {
		var pretty any
		if json.Unmarshal(v.Variables, &pretty) == nil {
			b, _ := json.MarshalIndent(pretty, "", "  ")
			f.Variables = string(b)
		}
	}
	if len(v.Examples) > 0 {
		f.Example = string(v.Examples[0])
	}
	s.withChoices(c, &f, t.BrandID)
	for p, o := range v.Overrides {
		f.Overrides[string(p)] = o
	}
	for p, fit := range v.Fit {
		f.Fit[string(p)] = string(fit)
	}
	return s.page(c, "template_edit", "templates", t.Key, f)
}

// sameSource reports whether a form's template equals a stored version,
// ignoring JSON formatting, so saving only a setting makes no new version.
func sameSource(a tmpl.Source, v *model.TemplateVersion) bool {
	norm := func(src tmpl.Source) string {
		canon := func(raw json.RawMessage) any {
			var x any
			if len(raw) == 0 || json.Unmarshal(raw, &x) != nil {
				return string(raw)
			}
			return x
		}
		var ex []any
		for _, e := range src.Examples {
			ex = append(ex, canon(e))
		}
		b, _ := json.Marshal(map[string]any{"b": src.Body, "s": src.Subject, "p": src.PreviewText, "o": src.Overrides, "f": src.Fit,
			"v": canon(src.Variables), "e": ex})
		return string(b)
	}
	stored := tmpl.Source{Body: v.Body, Subject: v.Subject, PreviewText: v.PreviewText, Overrides: v.Overrides, Fit: v.Fit,
		Variables: v.Variables, Examples: v.Examples}
	// No overrides is no overrides, however it is spelled.
	if len(stored.Overrides) == 0 && len(a.Overrides) == 0 {
		stored.Overrides, a.Overrides = nil, nil
	}
	if len(stored.Fit) == 0 && len(a.Fit) == 0 {
		stored.Fit, a.Fit = nil, nil
	}
	return norm(a) == norm(stored)
}

func (s *Server) saveTemplate(c *reqCtx) error {
	tid, err := pathUUID(c, id.Template, "template")
	if err != nil {
		return err
	}
	t, v, err := s.svc.Template(c.ctx(), c.actor, tid, 0)
	if err != nil {
		return err
	}
	f := templateForm{Template: t, Version: v}
	src, err := s.templateFromForm(c, &f)
	f.Key = t.Key
	s.withChoices(c, &f, t.BrandID)
	if err != nil {
		return s.formErr(c, "template_edit", "templates", t.Key, f, err)
	}
	settings := core.TemplateSettings{Name: &f.Name}
	if ap := model.TemplateApproval(f.Approval); f.Approval != "" && ap != t.Approval {
		settings.Approval = &ap
	}
	// One save: the settings and any new text change together or not at all.
	if !sameSource(src, v) {
		settings.Source = &src
	}
	_, nv, err := s.svc.UpdateTemplate(c.ctx(), c.actor, tid, settings)
	if err != nil {
		return s.formErr(c, "template_edit", "templates", t.Key, f, err)
	}
	if settings.Source == nil {
		return redirect(c, "/templates/"+id.Format(id.Template, t.ID), "Saved.")
	}
	return redirect(c, "/templates/"+id.Format(id.Template, t.ID), "Saved as version "+strconv.Itoa(nv.Version)+".")
}

func (s *Server) deleteTemplate(c *reqCtx) error {
	tid, err := pathUUID(c, id.Template, "template")
	if err != nil {
		return err
	}
	if err := s.svc.DeleteTemplate(c.ctx(), c.actor, tid); err != nil {
		return err
	}
	return redirect(c, "/templates", "Template deleted.")
}

// newsletterTemplatePreview renders a newsletter template form, with its
// example data, into the editor's preview frame as the email it makes.
func (s *Server) newsletterTemplatePreview(c *reqCtx) error {
	f := templateForm{Kind: string(model.TemplateNewsletter)}
	src, err := s.templateFromForm(c, &f)
	var b *model.Brand
	if err == nil {
		b, err = s.svc.ResolveBrand(c.ctx(), c.actor, f.Brand)
	}
	var is tmpl.Issue
	if err == nil {
		is, err = s.svc.PreviewNewsletterTemplate(c.ctx(), c.actor, src, nil, b.Timezone)
	}
	var r newsletter.Rendered
	if err == nil {
		r, err = s.svc.PreviewIssue(c.ctx(), c.actor, core.IssueInput{BrandID: b.ID, Subject: is.Subject, PreviewText: is.PreviewText, Body: is.Body})
	}
	if err != nil {
		return s.previewError(c, "previewing a newsletter template", err)
	}
	return s.writePreview(c, r.HTML)
}

// previewJSON renders the template form for the live preview.
func (s *Server) previewJSON(c *reqCtx) error {
	f := templateForm{}
	src, err := s.templateFromForm(c, &f)
	var renders []core.Rendition
	if err == nil {
		tz := "UTC"
		if b, berr := s.svc.ResolveBrand(c.ctx(), c.actor, f.Brand); berr == nil {
			tz = b.Timezone
		}
		renders, err = s.svc.PreviewTemplate(c.ctx(), c.actor, src, nil, nil, tz)
	}
	c.w.Header().Set("Content-Type", "application/json")
	c.w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		ae := apperr.As(err)
		if ae.Kind == apperr.KindInternal {
			return err
		}
		return json.NewEncoder(c.w).Encode(map[string]any{"error": ae.Message, "problems": ae.Problems})
	}
	return json.NewEncoder(c.w).Encode(map[string]any{"renditions": renders})
}

// Channels.

type channelsData struct {
	Channels []*model.Channel
	Brands   map[uuid.UUID]string
	// BrandList and Brand are the brand filter's choices and choice.
	BrandList []*model.Brand
	Brand     string
}

func (s *Server) channels(c *reqCtx) error {
	names, brands, err := s.brandNames(c)
	if err != nil {
		return err
	}
	d := channelsData{Brands: names, BrandList: brands, Brand: c.r.URL.Query().Get("brand")}
	var brandID *uuid.UUID
	if d.Brand != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, d.Brand)
		if err != nil {
			return err
		}
		brandID = &b.ID
	}
	if d.Channels, err = s.svc.Channels(c.ctx(), c.actor, brandID); err != nil {
		return err
	}
	return s.page(c, "channels", "channels", "Channels", d)
}

type channelForm struct {
	Providers []core.ProviderInfo
	Provider  *core.ProviderInfo
	Brands    []*model.Brand
	Brand     string
	Values    map[string]string
	Emulable  []platform.Provider
	Channel   *model.Channel
	// Apps are the org's developer apps for an OAuth provider.
	Apps []*model.ProviderApp
}

func (s *Server) channelForm(c *reqCtx, provider string) (*channelForm, error) {
	_, bs, err := s.brandNames(c)
	if err != nil {
		return nil, err
	}
	f := &channelForm{Providers: s.svc.Providers(c.actor.Livemode), Brands: bs, Values: map[string]string{}, Emulable: platform.Emulable()}
	for i := range f.Providers {
		if string(f.Providers[i].Provider) == provider || len(f.Providers) == 1 {
			f.Provider = &f.Providers[i]
		}
	}
	if f.Provider != nil && f.Provider.OAuth {
		apps, err := s.svc.ProviderApps(c.ctx(), c.actor)
		if err != nil {
			return nil, err
		}
		for _, a := range apps {
			if a.Provider == f.Provider.Provider {
				f.Apps = append(f.Apps, a)
			}
		}
	}
	return f, nil
}

func (s *Server) newChannel(c *reqCtx) error {
	f, err := s.channelForm(c, c.r.URL.Query().Get("provider"))
	if err != nil {
		return err
	}
	f.Brand = c.r.URL.Query().Get("brand")
	return s.page(c, "channel_new", "channels", "Connect a channel", f)
}

func (s *Server) createChannel(c *reqCtx) error {
	f, err := s.channelForm(c, c.r.PostFormValue("provider"))
	if err != nil {
		return err
	}
	f.Brand = c.r.PostFormValue("brand")
	if f.Provider == nil {
		return s.formErr(c, "channel_new", "channels", "Connect a channel", f, apperr.Invalid("provider_required", "provider", "Choose a platform."))
	}
	fields, values := providerFields(c.r.PostForm, f.Provider.Fields)
	maps.Copy(f.Values, values)
	b, err := s.svc.ResolveBrand(c.ctx(), c.actor, f.Brand)
	if err != nil {
		return s.formErr(c, "channel_new", "channels", "Connect a channel", f, chooseBrand(err))
	}
	ch, err := s.svc.ConnectChannel(c.ctx(), c.actor, core.ConnectInput{BrandID: b.ID, Provider: f.Provider.Provider, Fields: fields})
	if err != nil {
		return s.formErr(c, "channel_new", "channels", "Connect a channel", f, err)
	}
	return redirect(c, "/channels", "Connected "+ch.DisplayName+".")
}

func (s *Server) reconnectChannel(c *reqCtx) error {
	cid, err := pathUUID(c, id.Channel, "channel")
	if err != nil {
		return err
	}
	ch, err := s.svc.Channel(c.ctx(), c.actor, cid)
	if err != nil {
		return err
	}
	f, err := s.channelForm(c, string(ch.Provider))
	if err != nil {
		return err
	}
	f.Channel = ch
	for k, v := range ch.Settings {
		f.Values[k] = v
	}
	if c.r.Method == http.MethodGet || f.Provider == nil {
		return s.page(c, "channel_new", "channels", "Reconnect "+ch.DisplayName, f)
	}
	fields, _ := providerFields(c.r.PostForm, f.Provider.Fields)
	if _, err := s.svc.ReconnectChannel(c.ctx(), c.actor, cid, fields); err != nil {
		return s.formErr(c, "channel_new", "channels", "Reconnect "+ch.DisplayName, f, err)
	}
	return redirect(c, "/channels", "Reconnected.")
}

func (s *Server) toggleChannel(c *reqCtx) error {
	cid, err := pathUUID(c, id.Channel, "channel")
	if err != nil {
		return err
	}
	enable := c.r.PostFormValue("enable") == "1"
	if err := s.svc.SetChannelEnabled(c.ctx(), c.actor, cid, enable); err != nil {
		return err
	}
	return redirect(c, "/channels", "")
}

func (s *Server) deleteChannel(c *reqCtx) error {
	cid, err := pathUUID(c, id.Channel, "channel")
	if err != nil {
		return err
	}
	if err := s.svc.DeleteChannel(c.ctx(), c.actor, cid); err != nil {
		return err
	}
	return redirect(c, "/channels", "Channel disconnected.")
}

// Brands.

type brandForm struct {
	Brand    *model.Brand
	Name     string
	Slug     string
	Timezone string
	Policy   string
	Slots    string
	// UTMDomains is the form's text: domains separated by spaces, commas or lines.
	UTMDomains string
	Zones      []zoneGroup
	// Theme is the brand's email theme form (ADR 0024).
	Theme themeForm
}

// zoneGroup is one region's time zones, for the brand form's picker.
type zoneGroup struct {
	Region string
	Zones  []string
}

// zoneGroups splits timeZones by region, with UTC first.
var zoneGroups = func() []zoneGroup {
	groups := []zoneGroup{{Region: "UTC", Zones: []string{"UTC"}}}
	for _, z := range timeZones {
		region, _, _ := strings.Cut(z, "/")
		if last := &groups[len(groups)-1]; last.Region == region {
			last.Zones = append(last.Zones, z)
		} else {
			groups = append(groups, zoneGroup{Region: region, Zones: []string{z}})
		}
	}
	return groups
}()

func (s *Server) brands(c *reqCtx) error {
	bs, err := s.svc.Brands(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	return s.page(c, "brands", "brands", "Brands", bs)
}

func (s *Server) newBrand(c *reqCtx) error {
	return s.page(c, "brand_edit", "brands", "New brand", brandForm{Timezone: "America/Denver", Policy: "none", Zones: zoneGroups})
}

func (s *Server) createBrand(c *reqCtx) error {
	f := brandForm{Name: c.r.PostFormValue("name"), Slug: c.r.PostFormValue("slug"), Timezone: c.r.PostFormValue("timezone"),
		Policy: c.r.PostFormValue("approval_policy"), UTMDomains: c.r.PostFormValue("utm_domains"), Zones: zoneGroups}
	b, err := s.svc.CreateBrand(c.ctx(), c.actor, core.BrandInput{Name: f.Name, Slug: f.Slug, Timezone: f.Timezone, ApprovalPolicy: model.ApprovalPolicy(f.Policy),
		UTMDomains: splitDomains(f.UTMDomains)})
	if err != nil {
		return s.formErr(c, "brand_edit", "brands", "New brand", f, err)
	}
	return redirect(c, "/channels/new?brand="+id.Format(id.Brand, b.ID), "Brand created. Connect a channel to it.")
}

// brandForm is a brand's edit forms, filled from the brand.
func (s *Server) brandForm(c *reqCtx, b *model.Brand) (brandForm, error) {
	slots, err := s.svc.Slots(c.ctx(), c.actor, b.ID)
	if err != nil {
		return brandForm{}, err
	}
	f := brandForm{Brand: b, Name: b.Name, Slug: b.Slug, Timezone: b.Timezone, Policy: string(b.ApprovalPolicy), Slots: formatSlots(slots),
		UTMDomains: strings.Join(b.UTMDomains, "\n"), Zones: zoneGroups,
		Theme: themeForm{Accent: b.EmailTheme.Accent, PostalAddress: b.EmailTheme.PostalAddress, Footer: b.EmailTheme.Footer}}
	if f.Theme.Accent == "" {
		f.Theme.Accent = newsletter.DefaultAccent
	}
	if b.EmailTheme.LogoMediaID != nil {
		f.Theme.Logo = id.Format(id.Media, *b.EmailTheme.LogoMediaID)
	}
	if c.actor.Can(core.PermPostsRead) {
		if f.Theme.Images, _, err = s.svc.MediaList(c.ctx(), c.actor, core.MediaFilter{BrandID: &b.ID}, core.Page{Limit: 100}); err != nil {
			return brandForm{}, err
		}
	}
	return f, nil
}

func (s *Server) saveBrand(c *reqCtx) error {
	bid, err := pathUUID(c, id.Brand, "brand")
	if err != nil {
		return err
	}
	b, err := s.svc.Brand(c.ctx(), c.actor, bid)
	if err != nil {
		return err
	}
	f := brandForm{Brand: b, Name: c.r.PostFormValue("name"), Slug: c.r.PostFormValue("slug"), Timezone: c.r.PostFormValue("timezone"),
		Policy: c.r.PostFormValue("approval_policy"), Slots: c.r.PostFormValue("slots"), UTMDomains: c.r.PostFormValue("utm_domains"), Zones: zoneGroups}
	slots, err := parseSlots(f.Slots)
	if err != nil {
		return s.renderBrand(c, "brand_edit", b.Name+": settings", f, b, "settings", err)
	}
	// One save: the settings and the slots change together or not at all.
	if _, err := s.svc.UpdateBrand(c.ctx(), c.actor, bid, core.BrandInput{Name: f.Name, Slug: f.Slug, Timezone: f.Timezone, ApprovalPolicy: model.ApprovalPolicy(f.Policy),
		UTMDomains: splitDomains(f.UTMDomains), Slots: &slots}); err != nil {
		return s.renderBrand(c, "brand_edit", b.Name+": settings", f, b, "settings", err)
	}
	return redirect(c, "/brands/"+c.r.PathValue("id")+"/settings", "Saved.")
}

// splitDomains reads the brand form's domain list: separated by spaces,
// commas or lines.
func splitDomains(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// formatSlots writes slots one per line: "mon 09:00".
func formatSlots(slots []model.Slot) string {
	var lines []string
	for _, sl := range slots {
		lines = append(lines, weekdays[sl.Weekday]+" "+pad2(sl.MinuteOfDay/60)+":"+pad2(sl.MinuteOfDay%60))
	}
	return strings.Join(lines, "\n")
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// parseSlots reads "mon 09:00" lines; "weekdays 09:00" and "daily 09:00"
// expand.
func parseSlots(text string) ([]model.Slot, error) {
	var out []model.Slot
	var ps apperr.Problems
	for n, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.ToLower(line))
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			ps.Add("slot_invalid", "slots", "Line %d: write a day and a time, like \"mon 09:00\".", n+1)
			continue
		}
		t, err := time.Parse("15:04", fields[1])
		if err != nil {
			ps.Add("slot_invalid", "slots", "Line %d: %q is not a 24-hour time.", n+1, fields[1])
			continue
		}
		minute := t.Hour()*60 + t.Minute()
		var days []int
		switch fields[0] {
		case "daily":
			days = []int{0, 1, 2, 3, 4, 5, 6}
		case "weekdays":
			days = []int{1, 2, 3, 4, 5}
		case "weekends":
			days = []int{0, 6}
		default:
			day := strings.TrimSuffix(fields[0], ":")
			i := slices.Index(weekdays, day[:min(3, len(day))])
			if i < 0 {
				ps.Add("slot_invalid", "slots", "Line %d: %q is not a day.", n+1, fields[0])
				continue
			}
			days = []int{i}
		}
		for _, d := range days {
			out = append(out, model.Slot{Weekday: time.Weekday(d), MinuteOfDay: minute})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weekday != out[j].Weekday {
			return out[i].Weekday < out[j].Weekday
		}
		return out[i].MinuteOfDay < out[j].MinuteOfDay
	})
	return out, ps.Err("The slots are not valid.")
}
