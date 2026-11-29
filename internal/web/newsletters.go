// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/email"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/newsletter"
)

// Newsletters (ADR 0024).

type newslettersData struct {
	Brands    []*model.Brand
	BrandName map[string]string
	Brand     string
	Issues    []*model.Issue
	// Trend is how the latest sent issues did, of the brand filtered to.
	Trend *resultsTrend
	// The issue filters, as the URL has them, and each status's count
	// (Total and CountLabels as countLabels shows them).
	Status      string
	Query       string
	Statuses    []model.IssueStatus
	Counts      map[model.IssueStatus]int
	Total       string
	CountLabels map[model.IssueStatus]string
	// Older and Newer are the neighboring pages of issues, if any.
	Older, Newer string
	Accounts     []*model.MailAccount
	// Connections are the org's mail connections, which senders use, and
	// ConnectionName their names by ID.
	Connections    []*model.MailConnection
	ConnectionName map[string]string
	// NewConnection: the sender form connects a provider account too,
	// rather than choosing one of Connections; Connection is the one
	// chosen.
	NewConnection bool
	Connection    string
	// CanWrite shows "New issue"; CanConnect the account forms.
	CanWrite   bool
	CanConnect bool
	Providers  []core.MailProviderInfo
	Provider   *core.MailProviderInfo
	Values     map[string]string
	// For the guide.
	HasDefaults bool
	HasAddress  bool
	HasSent     bool
	// ThemePath is the email theme page the guide points to: the first
	// shown brand without a postal address, else the first shown brand.
	ThemePath         string
	themeNeedsAddress bool
}

func (s *Server) newslettersPage(c *reqCtx) error {
	d, err := s.newslettersData(c)
	if err != nil {
		return err
	}
	return s.page(c, "newsletters", "newsletters", "Newsletters", d)
}

// issuesPageSize is how many issues the newsletters page lists at once.
const issuesPageSize = 25

// link is the newsletters page's URL with these filters and a page cursor.
func (d *newslettersData) link(status, cursor, ref string) string {
	v := url.Values{}
	for k, val := range map[string]string{"status": status, "brand": d.Brand, "q": d.Query, cursor: ref} {
		if k != "" && val != "" {
			v.Set(k, val)
		}
	}
	if len(v) == 0 {
		return "/newsletters"
	}
	return "/newsletters?" + v.Encode()
}

// StatusLink is the URL for an issue status filter, keeping the others.
func (d *newslettersData) StatusLink(status string) string { return d.link(status, "", "") }

// Filtered says the issues are narrowed by the URL.
func (d *newslettersData) Filtered() bool { return d.Status != "" || d.Query != "" || d.Brand != "" }

func (s *Server) newslettersData(c *reqCtx) (*newslettersData, error) {
	q := c.r.URL.Query()
	d := &newslettersData{Brand: q.Get("brand"), Status: q.Get("status"), Query: strings.TrimSpace(q.Get("q")), BrandName: map[string]string{},
		Statuses: []model.IssueStatus{model.IssueDraft, model.IssuePendingApproval, model.IssueScheduled, model.IssueSending, model.IssueSent,
			model.IssuePartiallySent, model.IssueCanceled, model.IssueFailed}, CanWrite: c.actor.Can(core.PermNewslettersWrite),
		CanConnect: c.actor.Can(core.PermChannelsWrite), Providers: s.svc.MailProviders(c.actor.Livemode), Values: map[string]string{}}
	for i := range d.Providers {
		if string(d.Providers[i].Provider) == q.Get("provider") || d.Provider == nil {
			d.Provider = &d.Providers[i]
		}
	}
	var err error
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	var f core.IssueFilter
	for _, b := range d.Brands {
		d.BrandName[id.Format(id.Brand, b.ID)] = b.Name
		if d.Brand == "" || d.Brand == id.Format(id.Brand, b.ID) || d.Brand == b.Slug {
			d.HasAddress = d.HasAddress || b.EmailTheme.PostalAddress != ""
			if path := "/brands/" + id.Format(id.Brand, b.ID) + "/email-theme"; d.ThemePath == "" || b.EmailTheme.PostalAddress == "" && !d.themeNeedsAddress {
				d.ThemePath, d.themeNeedsAddress = path, b.EmailTheme.PostalAddress == ""
			}
		}
	}
	if d.Brand != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, d.Brand)
		if err != nil {
			return nil, err
		}
		f.BrandID = &b.ID
	}
	f.Status, f.Query = model.IssueStatus(d.Status), d.Query
	pg := core.Page{Limit: issuesPageSize}
	if u, err := id.Parse(id.Issue, q.Get("starting_after")); err == nil {
		pg.StartingAfter = u
	} else if u, err := id.Parse(id.Issue, q.Get("ending_before")); err == nil {
		pg.EndingBefore = u
	}
	var more bool
	if d.Issues, more, err = s.svc.Issues(c.ctx(), c.actor, f, pg); err != nil {
		return nil, err
	}
	if n := len(d.Issues); n > 0 {
		first, last := id.Format(id.Issue, d.Issues[0].ID), id.Format(id.Issue, d.Issues[n-1].ID)
		backward := pg.EndingBefore != uuid.Nil
		if backward && more || !backward && pg.StartingAfter != uuid.Nil {
			d.Newer = d.link(d.Status, "ending_before", first)
		}
		if backward || more {
			d.Older = d.link(d.Status, "starting_after", last)
		}
	}
	d.Trend = s.issueTrend(c, f.BrandID)
	if d.Counts, err = s.svc.IssueStatusCounts(c.ctx(), c.actor, f); err != nil {
		return nil, err
	}
	d.Total, d.CountLabels = countLabels(d.Counts)
	for _, is := range d.Issues {
		d.HasSent = d.HasSent || is.Status != model.IssueDraft
	}
	if d.Accounts, err = s.svc.MailAccounts(c.ctx(), c.actor, f.BrandID); err != nil {
		return nil, err
	}
	for _, a := range d.Accounts {
		d.HasDefaults = d.HasDefaults || len(a.DefaultAudiences) > 0
	}
	if d.Connections, err = s.svc.MailConnections(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	d.ConnectionName = map[string]string{}
	for _, mc := range d.Connections {
		d.ConnectionName[id.Format(id.MailConnection, mc.ID)] = mc.Name
	}
	d.NewConnection = len(d.Connections) == 0 || q.Get("connection") == "new"
	if !d.NewConnection {
		d.Connection = q.Get("connection")
	}
	return d, nil
}

// newMailAccount is the form for connecting a mail account, at ?provider=
// if given.
func (s *Server) newMailAccount(c *reqCtx) error {
	d, err := s.newslettersData(c)
	if err != nil {
		return err
	}
	if !d.CanConnect {
		return apperr.Forbidden("Your role cannot connect mail accounts.")
	}
	return s.page(c, "mail_account_new", "newsletters", "Connect a mail account", d)
}

// connectMailAccount adds a sender, through the connection chosen or
// through a new one made from the provider fields.
func (s *Server) connectMailAccount(c *reqCtx) error {
	f := c.r.PostForm
	in := core.MailAccountInput{FromName: f.Get("from_name"), FromEmail: f.Get("from_email"), ReplyTo: f.Get("reply_to")}
	var values map[string]string
	conn := f.Get("connection")
	if conn == "" || conn == "new" {
		in.Provider = email.Provider(f.Get("provider"))
		for _, p := range s.svc.MailProviders(c.actor.Livemode) {
			if p.Provider == in.Provider {
				in.Fields, values = providerFields(f, p.Fields)
			}
		}
	}
	// The page's data is loaded only to show the form again.
	fail := func(err error) error {
		d, derr := s.newslettersData(c)
		if derr != nil {
			return derr
		}
		maps.Copy(d.Values, values)
		d.Values["from_name"], d.Values["from_email"], d.Values["reply_to"] = in.FromName, in.FromEmail, in.ReplyTo
		d.NewConnection, d.Connection = len(d.Connections) == 0 || conn == "" || conn == "new", conn
		for i := range d.Providers {
			if d.Providers[i].Provider == in.Provider {
				d.Provider = &d.Providers[i]
			}
		}
		return s.formErr(c, "mail_account_new", "newsletters", "Connect a mail account", d, err)
	}
	b, err := s.svc.ResolveBrand(c.ctx(), c.actor, f.Get("brand"))
	if err != nil {
		return fail(chooseBrand(err))
	}
	in.BrandID = b.ID
	if conn != "" && conn != "new" {
		cid, err := id.Parse(id.MailConnection, conn)
		if err != nil {
			return fail(apperr.Invalid("connection_unknown", "connection", "Choose a mail connection."))
		}
		in.ConnectionID = &cid
	}
	ma, err := s.svc.ConnectMailAccount(c.ctx(), c.actor, in)
	if err != nil {
		return fail(err)
	}
	return redirect(c, "/mail-accounts/"+id.Format(id.MailAccount, ma.ID), "Added "+ma.FromEmail+". Choose default audiences if issues should go to some unless they name their own.")
}

type mailAccountData struct {
	Account *model.MailAccount
	// Connection is the one it sends through.
	Connection *model.MailConnection
	BrandName  string
	Audiences  []email.Audience
	// AudienceErr says why the provider's audiences could not be read.
	AudienceErr string
	CanWrite    bool
	Form        core.MailAccountUpdate
}

func (s *Server) mailAccountData(c *reqCtx) (*mailAccountData, error) {
	aid, err := pathUUID(c, id.MailAccount, "mail account")
	if err != nil {
		return nil, err
	}
	ma, err := s.svc.MailAccount(c.ctx(), c.actor, aid)
	if err != nil {
		return nil, err
	}
	d := &mailAccountData{Account: ma, CanWrite: c.actor.Can(core.PermChannelsWrite),
		Form: core.MailAccountUpdate{FromName: ma.FromName, FromEmail: ma.FromEmail, ReplyTo: ma.ReplyTo, DefaultAudiences: ma.DefaultAudiences}}
	if b, err := s.svc.Brand(c.ctx(), c.actor, ma.BrandID); err == nil {
		d.BrandName = b.Name
	}
	if ma.ConnectionID != nil {
		d.Connection, _ = s.svc.MailConnection(c.ctx(), c.actor, *ma.ConnectionID)
	}
	if d.Audiences, err = s.svc.MailAudiences(c.ctx(), c.actor, aid); err != nil {
		d.AudienceErr = apperr.As(err).Message
	}
	return d, nil
}

func (s *Server) mailAccountPage(c *reqCtx) error {
	d, err := s.mailAccountData(c)
	if err != nil {
		return err
	}
	return s.page(c, "newsletter_account", "newsletters", d.Account.FromEmail, d)
}

func (s *Server) saveMailAccount(c *reqCtx) error {
	d, err := s.mailAccountData(c)
	if err != nil {
		return err
	}
	f := c.r.PostForm
	d.Form = core.MailAccountUpdate{FromName: f.Get("from_name"), FromEmail: f.Get("from_email"), ReplyTo: f.Get("reply_to"),
		DefaultAudiences: f["audience"]}
	if _, err := s.svc.UpdateMailAccount(c.ctx(), c.actor, d.Account.ID, d.Form); err != nil {
		return s.formErr(c, "newsletter_account", "newsletters", d.Account.FromEmail, d, err)
	}
	return redirect(c, "/newsletters", "Saved "+d.Account.FromEmail+".")
}

func (s *Server) deleteMailAccount(c *reqCtx) error {
	aid, err := pathUUID(c, id.MailAccount, "mail account")
	if err != nil {
		return err
	}
	if err := s.svc.DeleteMailAccount(c.ctx(), c.actor, aid); err != nil {
		return err
	}
	return redirect(c, "/newsletters", "Removed the sender.")
}

// issueData is the editor: an issue (nil for a new one), the form, and
// the brand's accounts with their audiences to choose from.
// Delivered adds up the issue's delivered emails, for the click rate of
// what its sender reported.
func (d issueData) Delivered() int64 {
	if d.Issue == nil {
		return 0
	}
	return sumResults(d.Issue).Delivered
}

type issueData struct {
	Issue    *model.Issue
	Brand    *model.Brand
	Brands   []*model.Brand
	Subject  string
	Preview  string
	Body     string
	Accounts []accountChoice
	// Rendered is the issue as sent, for the plain-text view.
	Rendered *newsletter.Rendered
	// CanWrite edits and schedules; CanReview approves.
	CanWrite  bool
	CanReview bool
	SendAt    string
	// TestTo is the test form's addresses, kept across a failed send.
	TestTo string
	// TopDays and TopCount are the top posts block's choices; Inserted
	// says the block was just added to the body, unsaved.
	TopDays, TopCount int
	Inserted          bool
	// FromTemplate is the newsletter template that rendered the text,
	// while the text is as rendered.
	FromTemplate *model.Template
	// Retryable: it failed with nothing sent, so it can go back to draft.
	Retryable bool
	// Overdue: it waits for approval past its send time (overdueAt), by
	// Late ("9h"; empty in the minute around it).
	Overdue bool
	Late    string
	// Problems are what the providers say would make it fail at hand-off,
	// for an issue waiting for approval or to be handed off.
	Problems []core.IssueProblem
}

// Open says the issue can still be scheduled, moved or canceled: it is
// not sent, canceled or failed (core's stopIssue takes the same ones).
func (d issueData) Open() bool {
	if d.Issue == nil {
		return false
	}
	switch d.Issue.Status {
	case model.IssueDraft, model.IssuePendingApproval, model.IssueScheduled, model.IssueSending:
		return true
	}
	return false
}

// overdueAt says the issue waits for approval past its send time at now,
// so approving sends it within minutes rather than when it was planned
// (core's ReviewIssue moves the time up to the earliest possible).
func (d issueData) overdueAt(now time.Time) bool {
	is := d.Issue
	return is != nil && is.Status == model.IssuePendingApproval && is.SendAt != nil && is.SendAt.Before(now.Add(core.MinSendDelay))
}

// accountChoice is a mail account in the editor: whether the issue goes
// through it, and which audiences.
type accountChoice struct {
	Account     *model.MailAccount
	Use         bool
	Audiences   []email.Audience
	Chosen      []string
	AudienceErr string
}

// Editable reports whether the form can change the issue.
func (d *issueData) Editable() bool {
	return d.CanWrite && (d.Issue == nil || d.Issue.Status == model.IssueDraft)
}

// Field is a form field's name, for the accessibility of repeated inputs.
func (a accountChoice) Field() string { return "audience_" + id.Format(id.MailAccount, a.Account.ID) }

func (s *Server) issueData(c *reqCtx, is *model.Issue, brandRef string) (*issueData, error) {
	d := &issueData{Issue: is, CanWrite: c.actor.Can(core.PermNewslettersWrite), CanReview: c.actor.Can(core.PermPostsApprove), TopDays: 7, TopCount: 3}
	d.Retryable = is != nil && core.Retryable(is)
	if now := s.svc.Now(); d.overdueAt(now) {
		d.Overdue = true
		if late := now.Sub(*is.SendAt); late >= time.Minute {
			d.Late = human(late)
		}
	}
	var err error
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	switch {
	case is != nil:
		d.Subject, d.Preview, d.Body = is.Subject, is.PreviewText, is.Body
		if is.TemplateID != nil {
			d.FromTemplate, _, _ = s.svc.Template(c.ctx(), c.actor, *is.TemplateID, 0)
		}
		if d.Brand, err = s.svc.Brand(c.ctx(), c.actor, is.BrandID); err == nil && is.SendAt != nil {
			d.SendAt = is.SendAt.In(brandLoc(d.Brand)).Format("2006-01-02T15:04")
		}
	case brandRef != "":
		d.Brand, err = s.svc.ResolveBrand(c.ctx(), c.actor, brandRef)
	case len(d.Brands) > 0:
		d.Brand = d.Brands[0]
	}
	if err != nil {
		return nil, err
	}
	if d.Brand == nil {
		return d, nil
	}
	accts, err := s.svc.MailAccounts(c.ctx(), c.actor, &d.Brand.ID)
	if err != nil {
		return nil, err
	}
	for _, ma := range accts {
		ac := accountChoice{Account: ma}
		if is == nil {
			ac.Use, ac.Chosen = ma.Status == model.ConnectionActive && len(ma.DefaultAudiences) > 0, ma.DefaultAudiences
		}
		for _, dl := range deliveriesOf(is) {
			if dl.MailAccountID != nil && *dl.MailAccountID == ma.ID {
				ac.Use = true
				for _, a := range dl.Audiences {
					ac.Chosen = append(ac.Chosen, a.ID)
				}
			}
		}
		if d.Editable() {
			if ac.Audiences, err = s.svc.MailAudiences(c.ctx(), c.actor, ma.ID); err != nil {
				ac.AudienceErr = apperr.As(err).Message
			}
		}
		d.Accounts = append(d.Accounts, ac)
	}
	if is != nil {
		if r, err := s.svc.IssuePreview(c.ctx(), c.actor, is.ID); err == nil {
			d.Rendered = &r
		}
		if is.Status == model.IssuePendingApproval || is.Status == model.IssueScheduled {
			d.Problems, _ = s.svc.CheckIssue(c.ctx(), c.actor, is.ID) // best effort: the page shows without it
		}
	}
	return d, nil
}

func deliveriesOf(is *model.Issue) []model.IssueDelivery {
	if is == nil {
		return nil
	}
	return is.Deliveries
}

// formInput reads the editor's form into d and an IssueInput.
func (d *issueData) formInput(c *reqCtx) core.IssueInput {
	f := c.r.PostForm
	d.Subject, d.Preview, d.Body = f.Get("subject"), f.Get("preview_text"), f.Get("body")
	in := core.IssueInput{Subject: d.Subject, PreviewText: d.Preview, Body: d.Body, Deliveries: []core.DeliveryInput{}}
	if d.Brand != nil {
		in.BrandID = d.Brand.ID
	}
	for i := range d.Accounts {
		ac := &d.Accounts[i]
		ac.Use = slices.Contains(f["account"], id.Format(id.MailAccount, ac.Account.ID))
		ac.Chosen = f[ac.Field()]
		if ac.Use {
			in.Deliveries = append(in.Deliveries, core.DeliveryInput{MailAccountID: ac.Account.ID, Audiences: ac.Chosen})
		}
	}
	return in
}

func (s *Server) newIssue(c *reqCtx) error {
	d, err := s.issueData(c, nil, c.r.URL.Query().Get("brand"))
	if err != nil {
		return err
	}
	return s.page(c, "newsletter_edit", "newsletters", "New issue", d)
}

func (s *Server) createIssue(c *reqCtx) error {
	d, err := s.issueData(c, nil, c.r.PostFormValue("brand"))
	if err != nil {
		return err
	}
	in := d.formInput(c)
	if c.r.PostFormValue("insert") == "top_posts" {
		return s.insertTopPosts(c, d, "New issue")
	}
	is, err := s.svc.CreateIssue(c.ctx(), c.actor, in)
	if err != nil {
		return s.formErr(c, "newsletter_edit", "newsletters", "New issue", d, err)
	}
	return redirect(c, "/newsletters/"+id.Format(id.Issue, is.ID), "Saved the draft.")
}

// insertTopPosts adds the brand's top posts to the end of the body being
// written and shows the editor again, saving nothing: the writer edits
// the block like the rest of the issue (ADR 0024 phase 2).
func (s *Server) insertTopPosts(c *reqCtx, d *issueData, title string) error {
	if d.Brand == nil {
		return s.formErr(c, "newsletter_edit", "newsletters", title, d, chooseBrand(apperr.NotFound("brand")))
	}
	d.TopDays, _ = strconv.Atoi(c.r.PostFormValue("top_days"))
	d.TopCount, _ = strconv.Atoi(c.r.PostFormValue("top_count"))
	md, err := s.svc.TopPostsBlock(c.ctx(), c.actor, d.Brand.ID, d.TopDays, d.TopCount)
	if err != nil {
		return s.formErr(c, "newsletter_edit", "newsletters", title, d, err)
	}
	if body := strings.TrimRight(d.Body, " \r\n"); body != "" {
		md = body + "\n\n" + md
	}
	d.Body, d.Inserted = md, true
	return s.page(c, "newsletter_edit", "newsletters", title, d)
}

func (s *Server) loadIssue(c *reqCtx) (*model.Issue, error) {
	iid, err := pathUUID(c, id.Issue, "newsletter issue")
	if err != nil {
		return nil, err
	}
	return s.svc.Issue(c.ctx(), c.actor, iid)
}

func (s *Server) issuePage(c *reqCtx) error {
	is, err := s.loadIssue(c)
	if err != nil {
		return err
	}
	d, err := s.issueData(c, is, "")
	if err != nil {
		return err
	}
	return s.page(c, "newsletter_edit", "newsletters", is.Subject, d)
}

func (s *Server) saveIssue(c *reqCtx) error {
	is, err := s.loadIssue(c)
	if err != nil {
		return err
	}
	d, err := s.issueData(c, is, "")
	if err != nil {
		return err
	}
	in := d.formInput(c)
	if c.r.PostFormValue("insert") == "top_posts" {
		return s.insertTopPosts(c, d, is.Subject)
	}
	if _, err := s.svc.UpdateIssue(c.ctx(), c.actor, is.ID, in); err != nil {
		return s.formErr(c, "newsletter_edit", "newsletters", is.Subject, d, err)
	}
	return redirect(c, "/newsletters/"+c.r.PathValue("id"), "Saved the draft.")
}

// issueAction runs one of the editor's buttons and comes back to it.
func (s *Server) issueAction(c *reqCtx) error {
	is, err := s.loadIssue(c)
	if err != nil {
		return err
	}
	f := c.r.PostForm
	var notice string
	switch f.Get("action") {
	case "schedule":
		var at string
		b, berr := s.svc.Brand(c.ctx(), c.actor, is.BrandID)
		if berr != nil {
			return berr
		}
		if at, err = brandTime(b, f.Get("send_at"), "send_at"); err == nil {
			t, _ := time.Parse(time.RFC3339, at)
			was := is.Status
			if is, err = s.svc.ScheduleIssue(c.ctx(), c.actor, is.ID, t); err == nil {
				notice = "Scheduled."
				switch {
				case was != model.IssueDraft:
					notice = "Moved."
				case is.Status == model.IssuePendingApproval:
					notice = "Sent for approval."
				}
			}
		}
	case "unschedule":
		if _, err = s.svc.UnscheduleIssue(c.ctx(), c.actor, is.ID); err == nil {
			notice = "Back to draft; it needs scheduling again."
		}
	case "cancel":
		if _, err = s.svc.CancelIssue(c.ctx(), c.actor, is.ID); err == nil {
			notice = "Canceled."
		}
	case "approve", "reject":
		approve := f.Get("action") == "approve"
		if _, err = s.svc.ReviewIssue(c.ctx(), c.actor, is.ID, approve, f.Get("note")); err == nil {
			notice = "Approved."
			if !approve {
				notice = "Rejected: it is a draft again."
			}
		}
	case "test":
		var acct uuid.UUID
		if acct, err = id.Parse(id.MailAccount, f.Get("test_account")); err != nil {
			err = apperr.Invalid("mail_account_required", "test_account", "Choose a mail account to send the test through.")
		} else {
			to := strings.FieldsFunc(f.Get("test_to"), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' })
			if err = s.svc.SendTestIssue(c.ctx(), c.actor, is.ID, core.TestIssueInput{MailAccountID: acct, To: to}); err == nil {
				notice = "Test sent."
			}
		}
	default:
		err = apperr.Invalid("action_unknown", "action", "Unknown action.")
	}
	if err != nil {
		cur, lerr := s.loadIssue(c)
		if lerr != nil {
			return lerr
		}
		d, derr := s.issueData(c, cur, "")
		if derr != nil {
			return derr
		}
		if f.Get("send_at") != "" {
			d.SendAt = f.Get("send_at")
		}
		d.TestTo = f.Get("test_to")
		return s.formErr(c, "newsletter_edit", "newsletters", cur.Subject, d, err)
	}
	return redirect(c, "/newsletters/"+c.r.PathValue("id"), notice)
}

// previewCSP lets a preview frame show an email as a mail client would:
// its inline styles and remote images, but no scripts, forms or plugins,
// in a sandbox of its own origin, framed only by the dashboard.
const previewCSP = "default-src 'none'; img-src https: data: 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox"

// writePreview serves an email's HTML to a preview frame, in light mode,
// as most mail apps show it, or with ?scheme=dark as apps in dark mode do;
// never in the viewer's own mode, which would make the preview differ from
// the inbox.
func (s *Server) writePreview(c *reqCtx, html string) error {
	html = newsletter.InScheme(html, c.r.URL.Query().Get("scheme") == "dark")
	h := c.w.Header()
	h.Set("Content-Security-Policy", previewCSP)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	_, err := c.w.Write([]byte(html))
	return err
}

// issuePreview is a stored issue's HTML, for the editor's frames.
func (s *Server) issuePreview(c *reqCtx) error {
	iid, err := pathUUID(c, id.Issue, "newsletter issue")
	if err != nil {
		return err
	}
	r, err := s.svc.IssuePreview(c.ctx(), c.actor, iid)
	if err != nil {
		return err
	}
	return s.writePreview(c, r.HTML)
}

// renderPreview renders the editor's unsaved form into its preview frame.
func (s *Server) renderPreview(c *reqCtx) error {
	f := c.r.PostForm
	in := core.IssueInput{Subject: f.Get("subject"), PreviewText: f.Get("preview_text"), Body: f.Get("body")}
	b, err := s.svc.ResolveBrand(c.ctx(), c.actor, f.Get("brand"))
	if err == nil {
		in.BrandID = b.ID
		for _, ref := range f["account"] {
			if aid, perr := id.Parse(id.MailAccount, ref); perr == nil {
				in.Deliveries = append(in.Deliveries, core.DeliveryInput{MailAccountID: aid})
			}
		}
		var r newsletter.Rendered
		if r, err = s.svc.PreviewIssue(c.ctx(), c.actor, in); err == nil {
			return s.writePreview(c, r.HTML)
		}
	}
	return s.previewError(c, "previewing a newsletter", err)
}

// previewError shows why a preview could not be rendered, in its frame.
func (s *Server) previewError(c *reqCtx, doing string, err error) error {
	status, msg, fault := s.serverFault(c.w, c.r, doing, err)
	html := template.HTMLEscapeString(msg)
	if !fault {
		status, html = http.StatusUnprocessableEntity, template.HTMLEscapeString(apperr.As(err).Message)+problems(err)
	}
	c.w.WriteHeader(status)
	return s.writePreview(c, `<!DOCTYPE html><html lang="en"><body style="font-family:sans-serif;padding:16px;color:#b91c1c">`+html+`</body></html>`)
}

// problems lists an error's problems as HTML.
func problems(err error) string {
	var b strings.Builder
	for _, p := range apperr.As(err).Problems {
		b.WriteString("<p>" + template.HTMLEscapeString(p.Message) + "</p>")
	}
	return b.String()
}

// themeForm is the brand page's email theme form.
type themeForm struct {
	Logo, Accent, PostalAddress, Footer string
	Images                              []*model.Media
}

func (s *Server) saveEmailTheme(c *reqCtx) error {
	b, err := s.pathBrand(c)
	if err != nil {
		return err
	}
	f := c.r.PostForm
	logo := f.Get("logo")
	fail := func(err error) error {
		bf, ferr := s.brandForm(c, b)
		if ferr != nil {
			return ferr
		}
		bf.Theme = themeForm{Logo: logo, Accent: f.Get("accent"), PostalAddress: f.Get("postal_address"), Footer: f.Get("footer"),
			Images: bf.Theme.Images}
		return s.renderBrand(c, "brand_theme", b.Name+": email theme", bf, b, "theme", err)
	}
	// A new logo uploaded here goes to the media library, kept, and is
	// chosen; shown again with a problem, the form has it chosen already.
	if fh := uploadedFile(c, "logo_file"); fh != nil {
		data, err := readFile(fh)
		if err != nil {
			return fail(err)
		}
		m, err := s.svc.CreateMedia(c.ctx(), c.actor, core.MediaInput{BrandID: b.ID, Data: data, Filename: fh.Filename, Alt: b.Name, Keep: true})
		if err != nil {
			return fail(err)
		}
		logo = id.Format(id.Media, m.ID)
		f.Set("logo", logo)
	}
	in, err := themeInput(c)
	if err != nil {
		return fail(err)
	}
	if _, err := s.svc.SetEmailTheme(c.ctx(), c.actor, b.ID, in); err != nil {
		return fail(err)
	}
	return redirect(c, "/brands/"+c.r.PathValue("id")+"/email-theme", "Saved the email theme.")
}
