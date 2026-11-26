// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/opsched"
)

// API keys.

type keysData struct {
	Keys   []*model.APIKey
	Brands []*model.Brand
	Scopes []core.Permission
	// Admin are the explicit-only scopes a member can add (ADR 0019).
	Admin   []core.ScopeInfo
	NewKey  string
	NewName string
	// Rolled says NewKey replaced a key whose old secret still works.
	Rolled  bool
	BaseURL string
	// Form is the new-key form's values, shown again with its problems.
	Form url.Values
}

func (s *Server) keysData(c *reqCtx) (*keysData, error) {
	keys, err := s.svc.APIKeysInMode(c.ctx(), c.actor)
	if err != nil {
		return nil, err
	}
	d := &keysData{Scopes: slices.Sorted(slices.Values(core.KeyScopes)), Admin: core.AdminScopeInfo(), BaseURL: baseURL(c), Keys: keys}
	slices.SortFunc(d.Admin, func(a, b core.ScopeInfo) int { return strings.Compare(string(a.Scope), string(b.Scope)) })
	if d.Brands, err = s.svc.Brands(c.ctx(), c.actor); err != nil {
		return nil, err
	}
	return d, nil
}

func baseURL(c *reqCtx) string {
	scheme := "https"
	if c.r.TLS == nil && c.r.Header.Get("X-Forwarded-Proto") != "https" && strings.HasPrefix(c.r.Host, "localhost") {
		scheme = "http"
	}
	return scheme + "://" + c.r.Host
}

func (s *Server) keys(c *reqCtx) error {
	d, err := s.keysData(c)
	if err != nil {
		return err
	}
	return s.page(c, "keys", "keys", "API keys", d)
}

// keyFormFields are the new-key form's fields, carried through the
// password confirmation so nothing typed is lost; none is a secret.
var keyFormFields = []string{"name", "access", "scopes", "admin", "expires", "expires_on", "brand"}

// newKey shows the form, asking first for the password confirmation that
// creating a key needs, so it is not asked for after the form is filled
// in. Its query fills the form: what was typed before a confirmation.
func (s *Server) newKey(c *reqCtx) error {
	if !s.svc.InSudo(c.session) {
		return confirmForKey(c, c.r.URL.Query())
	}
	d, err := s.keysData(c)
	if err != nil {
		return err
	}
	if q := c.r.URL.Query(); len(q) > 0 {
		d.Form = keyForm(q)
	}
	return s.page(c, "key_new", "keys", "New API key", d)
}

// keyForm is form's new-key fields alone.
func keyForm(form url.Values) url.Values {
	out := url.Values{}
	for _, k := range keyFormFields {
		if v, ok := form[k]; ok {
			out[k] = v
		}
	}
	return out
}

// confirmForKey sends the person to confirm their password, then back to
// the new-key form filled with form's fields.
func confirmForKey(c *reqCtx, form url.Values) error {
	next := "/keys/new"
	if q := keyForm(form).Encode(); q != "" {
		next += "?" + q
	}
	return redirect(c, "/confirm?next="+url.QueryEscape(next), "Confirm your password to create a key.")
}

func (s *Server) createKey(c *reqCtx) error {
	d, err := s.keysData(c)
	if err != nil {
		return err
	}
	d.Form = c.r.PostForm
	in := core.APIKeyInput{Name: c.r.PostFormValue("name"), Livemode: c.actor.Livemode, Scopes: c.r.PostForm["scopes"]}
	if c.r.PostFormValue("access") == "full" {
		in.Scopes = nil
	}
	if admin := c.r.PostForm["admin"]; len(admin) > 0 {
		// Admin scopes are held only when listed, and listing any scope
		// ends "full access": spell the integration scopes out.
		if len(in.Scopes) == 0 {
			for _, p := range core.KeyScopes {
				in.Scopes = append(in.Scopes, string(p))
			}
		}
		in.Scopes = append(in.Scopes, admin...)
	}
	expires, err := keyExpiry(c.r.PostFormValue("expires"), c.r.PostFormValue("expires_on"), time.Now())
	if err != nil {
		return s.formErr(c, "key_new", "keys", "New API key", d, err)
	}
	in.Expires = expires
	if ref := c.r.PostFormValue("brand"); ref != "" {
		b, err := s.svc.ResolveBrand(c.ctx(), c.actor, ref)
		if err != nil {
			return s.formErr(c, "key_new", "keys", "New API key", d, err)
		}
		in.BrandID = &b.ID
	}
	plain, k, err := s.svc.CreateAPIKey(c.ctx(), c.actor, c.session, in)
	if err != nil {
		if core.NeedsReauth(err) {
			// The confirmation lapsed while the form was filled in.
			return confirmForKey(c, c.r.PostForm)
		}
		return s.formErr(c, "key_new", "keys", "New API key", d, err)
	}
	d.NewKey, d.NewName = plain, k.Name
	d.Keys = append([]*model.APIKey{k}, d.Keys...)
	return s.page(c, "keys", "keys", "API keys", d)
}

// keyExpiry turns the form's choice into an expiry time (nil: never).
func keyExpiry(choice, on string, now time.Time) (*time.Time, error) {
	var t time.Time
	switch choice {
	case "", "never":
		return nil, nil
	case "30d":
		t = now.AddDate(0, 0, 30)
	case "90d":
		t = now.AddDate(0, 0, 90)
	case "1y":
		t = now.AddDate(1, 0, 0)
	case "date":
		d, err := time.Parse("2006-01-02", on)
		if err != nil {
			return nil, apperr.Invalid("expires_invalid", "expires_on", "Pick the date the key stops working.")
		}
		t = d.Add(24*time.Hour - time.Second) // the end of that day, UTC
	default:
		return nil, apperr.Invalid("expires_invalid", "expires", "Choose when the key expires.")
	}
	if !t.After(now) {
		return nil, apperr.Invalid("expires_invalid", "expires_on", "The expiry date must be in the future.")
	}
	return &t, nil
}

type keyDetailData struct {
	Key       *model.APIKey
	Brand     *model.Brand
	Creator   *actorRef
	Posts     []*model.Post
	CanManage bool
}

// keyDetail shows a key's definition (never its secret) and the posts it
// made.
func (s *Server) keyDetail(c *reqCtx) error {
	kid, err := pathUUID(c, id.APIKey, "API key")
	if err != nil {
		return err
	}
	k, err := s.svc.APIKey(c.ctx(), c.actor, kid)
	if err != nil {
		return err
	}
	d := keyDetailData{Key: k, Creator: s.whoIs(c, k.CreatedBy, nil), CanManage: c.actor.Can(core.PermKeysWrite)}
	if k.BrandID != nil {
		if d.Brand, err = s.optionalBrand(c, *k.BrandID); err != nil {
			return err
		}
	}
	if k.Livemode == c.actor.Livemode {
		d.Posts, _, err = s.svc.Posts(c.ctx(), c.actor, core.PostFilter{CreatedByKey: &k.ID}, core.Page{Limit: 20})
		if err != nil {
			return err
		}
	}
	return s.page(c, "key_detail", "keys", "API key", d)
}

type memberDetailData struct {
	Member *model.Membership
	Posts  []*model.Post
	IsYou  bool
}

// memberDetail shows a member's profile and the posts they made.
func (s *Server) memberDetail(c *reqCtx) error {
	uid, err := pathUUID(c, id.User, "member")
	if err != nil {
		return err
	}
	m, err := s.svc.Member(c.ctx(), c.actor, uid)
	if err != nil {
		return err
	}
	d := memberDetailData{Member: m, IsYou: uid == c.user.ID}
	d.Posts, _, err = s.svc.Posts(c.ctx(), c.actor, core.PostFilter{CreatedByUser: &uid}, core.Page{Limit: 20})
	if err != nil {
		return err
	}
	title := m.UserEmail
	if m.UserName != "" {
		title = m.UserName
	}
	return s.page(c, "member_detail", "org", title, d)
}

// rollKey replaces a key's secret; the old one works for core.DefaultRollOverlap.
func (s *Server) rollKey(c *reqCtx) error {
	kid, err := pathUUID(c, id.APIKey, "API key")
	if err != nil {
		return err
	}
	plain, k, err := s.svc.RollAPIKey(c.ctx(), c.actor, c.session, kid, core.DefaultRollOverlap)
	if err != nil {
		if core.NeedsReauth(err) {
			return redirect(c, "/confirm?next=/keys", "Confirm your password to roll a key.")
		}
		return err
	}
	d, err := s.keysData(c)
	if err != nil {
		return err
	}
	d.NewKey, d.NewName, d.Rolled = plain, k.Name, true
	return s.page(c, "keys", "keys", "API keys", d)
}

func (s *Server) revokeKey(c *reqCtx) error {
	kid, err := pathUUID(c, id.APIKey, "API key")
	if err != nil {
		return err
	}
	if _, err := s.svc.RevokeAPIKey(c.ctx(), c.actor, kid); err != nil {
		return err
	}
	return redirect(c, "/keys", "Key revoked.")
}

// Webhooks.

// endpointForm is the new-endpoint form, kept across a problem.
type endpointForm struct{ URL, Description string }

type webhooksData struct {
	Endpoints  []*model.WebhookEndpoint
	EventTypes []string
	Secret     string
	SecretFor  string
	Form       endpointForm
}

func (s *Server) webhooks(c *reqCtx) error {
	eps, err := s.svc.Endpoints(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	return s.page(c, "webhooks", "webhooks", "Webhooks", webhooksData{Endpoints: eps, EventTypes: core.EventTypes})
}

func (s *Server) newWebhook(c *reqCtx) error {
	return s.page(c, "webhook_new", "webhooks", "New endpoint", webhooksData{EventTypes: core.EventTypes})
}

func (s *Server) createWebhook(c *reqCtx) error {
	eps, err := s.svc.Endpoints(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	d := webhooksData{Endpoints: eps, EventTypes: core.EventTypes, Form: endpointForm{URL: c.r.PostFormValue("url"), Description: c.r.PostFormValue("description")}}
	types := c.r.PostForm["events"]
	if len(types) == 0 || c.r.PostFormValue("all") == "1" {
		types = []string{"*"}
	}
	ep, secret, err := s.svc.CreateEndpoint(c.ctx(), c.actor, core.EndpointInput{URL: d.Form.URL, Description: &d.Form.Description, EventTypes: types})
	if err != nil {
		return s.formErr(c, "webhook_new", "webhooks", "New endpoint", d, err)
	}
	d.Endpoints = append(d.Endpoints, ep)
	d.Secret, d.SecretFor, d.Form = secret, ep.URL, endpointForm{}
	return s.page(c, "webhooks", "webhooks", "Webhooks", d)
}

type webhookDetailData struct {
	Endpoint   *model.WebhookEndpoint
	Deliveries []model.Delivery
	EventTypes []string
	Secret     string
}

func (s *Server) webhookDetail(c *reqCtx) error {
	eid, err := pathUUID(c, id.WebhookEndpoint, "webhook endpoint")
	if err != nil {
		return err
	}
	ep, err := s.svc.Endpoint(c.ctx(), c.actor, eid)
	if err != nil {
		return err
	}
	ds, _, err := s.svc.Deliveries(c.ctx(), c.actor, eid, core.Page{Limit: 50})
	if err != nil {
		return err
	}
	return s.page(c, "webhook_detail", "webhooks", "Webhook endpoint", webhookDetailData{Endpoint: ep, Deliveries: ds, EventTypes: core.EventTypes})
}

func (s *Server) updateWebhook(c *reqCtx) error {
	eid, err := pathUUID(c, id.WebhookEndpoint, "webhook endpoint")
	if err != nil {
		return err
	}
	enabled := c.r.PostFormValue("enabled") == "1"
	types := c.r.PostForm["events"]
	if len(types) == 0 || c.r.PostFormValue("all") == "1" {
		types = []string{"*"}
	}
	description := c.r.PostFormValue("description")
	if _, err := s.svc.UpdateEndpoint(c.ctx(), c.actor, eid, core.EndpointInput{URL: c.r.PostFormValue("url"),
		Description: &description, EventTypes: types, Enabled: &enabled}); err != nil {
		return err
	}
	return redirect(c, "/webhooks/"+c.r.PathValue("id"), "Saved.")
}

func (s *Server) rollWebhook(c *reqCtx) error {
	eid, err := pathUUID(c, id.WebhookEndpoint, "webhook endpoint")
	if err != nil {
		return err
	}
	secret, err := s.svc.RollEndpointSecret(c.ctx(), c.actor, eid, core.DefaultRollOverlap)
	if err != nil {
		return err
	}
	ep, err := s.svc.Endpoint(c.ctx(), c.actor, eid)
	if err != nil {
		return err
	}
	ds, _, err := s.svc.Deliveries(c.ctx(), c.actor, eid, core.Page{Limit: 50})
	if err != nil {
		return err
	}
	return s.page(c, "webhook_detail", "webhooks", "Webhook endpoint", webhookDetailData{Endpoint: ep, Deliveries: ds, EventTypes: core.EventTypes, Secret: secret})
}

func (s *Server) deleteWebhook(c *reqCtx) error {
	eid, err := pathUUID(c, id.WebhookEndpoint, "webhook endpoint")
	if err != nil {
		return err
	}
	if err := s.svc.DeleteEndpoint(c.ctx(), c.actor, eid); err != nil {
		return err
	}
	return redirect(c, "/webhooks", "Endpoint deleted.")
}

func (s *Server) resendDelivery(c *reqCtx) error {
	did, err := pathUUID(c, id.Delivery, "webhook delivery")
	if err != nil {
		return err
	}
	if err := s.svc.ResendDelivery(c.ctx(), c.actor, did); err != nil {
		return err
	}
	return redirect(c, safeNext(c.r.PostFormValue("back")), "Queued for delivery.")
}

// Events.

type eventsData struct {
	Events []*model.Event
	// Next links the older page, keeping the filters.
	Next string
	Type string
	// Object is the ID of the record the events are about, if given.
	Object string
	Types  []string
}

func (s *Server) events(c *reqCtx) error {
	q := c.r.URL.Query()
	pg := core.Page{Limit: 50}
	if u, err := id.Parse(id.Event, q.Get("after")); err == nil {
		pg.StartingAfter = u
	}
	d := eventsData{Type: q.Get("type"), Object: strings.TrimSpace(q.Get("object")), Types: core.EventTypes}
	evs, more, err := s.svc.EventsAbout(c.ctx(), c.actor, d.Type, d.Object, pg)
	if err != nil {
		return err
	}
	d.Events = evs
	if more && len(evs) > 0 {
		d.Next = "/events?" + filterQuery(map[string]string{"type": d.Type, "object": d.Object, "after": id.Format(id.Event, evs[len(evs)-1].ID)})
	}
	return s.page(c, "events", "events", "Events", d)
}

// requestsData is the request log page (ADR 0032).
type requestsData struct {
	Requests []model.APIRequest
	// Keys names the org's API keys by ID.
	Keys  map[uuid.UUID]string
	Class string
	// Search is a request ID or the start of a path.
	Search string
	// Next links the older page, keeping the filters.
	Next string
}

// By says who made a request: the API key's name, or a CLI sign-in.
func (d requestsData) By(r model.APIRequest) string {
	if r.KeyID == nil {
		return "CLI sign-in"
	}
	if name, ok := d.Keys[*r.KeyID]; ok {
		return name
	}
	return "a revoked key"
}

func (s *Server) requests(c *reqCtx) error {
	q := c.r.URL.Query()
	pg := core.Page{Limit: 50}
	if u, err := id.Parse(id.Request, q.Get("after")); err == nil {
		pg.StartingAfter = u
	}
	d := requestsData{Keys: map[uuid.UUID]string{}, Class: q.Get("status"), Search: strings.TrimSpace(q.Get("q"))}
	f := core.RequestFilter{Search: d.Search}
	switch d.Class {
	case "2xx", "4xx", "5xx":
		f.StatusClass = int(d.Class[0] - '0')
	default:
		d.Class = ""
	}
	if len(d.Search) > 200 {
		return apperr.Invalid("query_too_long", "q", "Search for at most 200 characters.")
	}
	reqs, more, err := s.svc.APIRequests(c.ctx(), c.actor, f, pg)
	if err != nil {
		return err
	}
	d.Requests = reqs
	if more && len(reqs) > 0 {
		d.Next = "/logs?" + filterQuery(map[string]string{"status": d.Class, "q": d.Search, "after": id.Format(id.Request, reqs[len(reqs)-1].ID)})
	}
	keys, err := s.svc.APIKeys(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	for _, k := range keys {
		d.Keys[k.ID] = k.Name
	}
	return s.page(c, "requests", "requests", "Request log", d)
}

func (s *Server) eventDetail(c *reqCtx) error {
	eid, err := pathUUID(c, id.Event, "event")
	if err != nil {
		return err
	}
	e, err := s.svc.Event(c.ctx(), c.actor, eid)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(core.ViewEvent(e), "", "  ")
	return s.page(c, "event_detail", "events", e.Type, struct {
		Event *model.Event
		JSON  string
	}{e, string(b)})
}

// Org.

type orgData struct {
	Org         *model.Org
	Members     []model.Membership
	Roles       []model.Role
	Invitations []*model.Invitation
	// InviteLink is shown once, after inviting Invited; InviteEmailed says
	// it was emailed to them (ADR 0034), or InviteEmailError why not.
	InviteLink       string
	Invited          *model.Invitation
	InviteEmailed    bool
	InviteEmailError string
	// InviteEmail and InviteRole are the invite form's, shown again with
	// its problems.
	InviteEmail, InviteRole string
	IsOwner                 bool
	IsAdmin                 bool
	// Usage is shown, against the org's limits, to those who manage it
	// when it has limits (ADR 0031).
	Usage *model.OrgUsage
}

// Limited reports whether the org has any limit.
func (d *orgData) Limited() bool {
	l := d.Org.Limits
	return l.Brands != nil || l.Channels != nil || l.Members != nil || l.PostsMonth != nil
}

func (s *Server) orgPage(c *reqCtx) error {
	d, err := s.orgData(c)
	if err != nil {
		return err
	}
	return s.page(c, "org", "org", "Organization", d)
}

func (s *Server) orgData(c *reqCtx) (*orgData, error) {
	ms, err := s.svc.Members(c.ctx(), c.actor)
	if err != nil {
		return nil, err
	}
	d := &orgData{Org: c.org, Members: ms, Roles: []model.Role{model.RoleOwner, model.RoleAdmin, model.RoleEditor, model.RoleViewer},
		IsOwner: c.actor.Can(core.PermOrgWrite), IsAdmin: c.actor.Can(core.PermMembersWrite)}
	if d.IsAdmin {
		if d.Invitations, err = s.svc.Invitations(c.ctx(), c.actor); err != nil {
			return nil, err
		}
		if d.Limited() {
			if d.Usage, err = s.svc.Usage(c.ctx(), c.actor, time.Now()); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

// billing sends an owner to the install's billing page with a signed
// hand-off (ADR 0031).
func (s *Server) billing(c *reqCtx) error {
	link, err := s.svc.BillingLink(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	http.Redirect(c.w, c.r, link, http.StatusSeeOther) //nolint:gosec // G710: the address is ARALDO_BILLING_URL, set by the operator, not the request
	return nil
}

func (s *Server) saveOrg(c *reqCtx) error {
	if err := s.svc.UpdateOrg(c.ctx(), c.actor, c.session, c.r.PostFormValue("name"), c.r.PostFormValue("require_mfa") == "1"); err != nil {
		if core.NeedsReauth(err) {
			return redirect(c, "/confirm?next=/org", "Confirm your password to stop requiring two-factor authentication.")
		}
		d, derr := s.orgData(c)
		if derr != nil {
			return derr
		}
		return s.formErr(c, "org", "org", "Organization", d, err)
	}
	return redirect(c, "/org", "Saved.")
}

func (s *Server) deleteOrg(c *reqCtx) error {
	name := c.org.Name
	if err := s.svc.DeleteOrg(c.ctx(), c.actor, c.session, c.r.PostFormValue("confirm")); err != nil {
		if core.NeedsReauth(err) {
			return redirect(c, "/confirm?next=/org", "Confirm your password to delete the org.")
		}
		d, derr := s.orgData(c)
		if derr != nil {
			return derr
		}
		return s.formErr(c, "org", "org", "Organization", d, err)
	}
	return redirect(c, "/", name+" was deleted.")
}

func (s *Server) changeMember(c *reqCtx) error {
	uid, err := pathUUID(c, id.User, "member")
	if err != nil {
		return err
	}
	if c.r.PostFormValue("action") == "remove" {
		if err := s.svc.RemoveMember(c.ctx(), c.actor, c.session, uid); err != nil {
			return ownerErr(c, err, "remove an owner")
		}
		return redirect(c, "/org", "Removed.")
	}
	if err := s.svc.SetMemberRole(c.ctx(), c.actor, c.session, uid, model.Role(c.r.PostFormValue("role"))); err != nil {
		return ownerErr(c, err, "change an owner")
	}
	return redirect(c, "/org", "Role changed.")
}

// ownerErr sends a member who must re-authenticate to change owners to
// confirm their password and come back to the org page.
func ownerErr(c *reqCtx, err error, what string) error {
	if core.NeedsReauth(err) {
		return redirect(c, "/confirm?next=/org", "Confirm your password to "+what+".")
	}
	return err
}

// auditData is a page of the audit log, with its neighbors' URLs.
type auditData struct {
	Events       []model.AuditEvent
	Older, Newer string
	// Action and Target are the filters: an action's start, a target.
	Action, Target string
}

// auditPageSize is how many audit events a page shows.
const auditPageSize = 100

// audit is the audit log, newest first, paged by cursor: ?after= an
// event for older ones, ?before= for newer.
func (s *Server) audit(c *reqCtx) error {
	pg := core.Page{Limit: auditPageSize}
	q := c.r.URL.Query()
	if u, err := id.Parse(id.AuditEvent, q.Get("after")); err == nil {
		pg.StartingAfter = u
	} else if u, err := id.Parse(id.AuditEvent, q.Get("before")); err == nil {
		pg.EndingBefore = u
	}
	d := auditData{Action: strings.TrimSpace(q.Get("action")), Target: strings.TrimSpace(q.Get("target"))}
	evs, more, err := s.svc.AuditEventsMatching(c.ctx(), c.actor, core.AuditFilter{Action: d.Action, Target: d.Target}, pg)
	if err != nil {
		return err
	}
	d.Events = evs
	link := func(dir string, at uuid.UUID) string {
		return "/org/audit?" + filterQuery(map[string]string{"action": d.Action, "target": d.Target, dir: id.Format(id.AuditEvent, at)})
	}
	if n := len(evs); n > 0 {
		backward := pg.EndingBefore != uuid.Nil
		if backward && more || !backward && pg.StartingAfter != uuid.Nil {
			d.Newer = link("before", evs[0].ID)
		}
		if backward || more {
			d.Older = link("after", evs[n-1].ID)
		}
	}
	return s.page(c, "audit", "org", "Audit log", d)
}

func (s *Server) tasks(c *reqCtx) error {
	ts, err := s.svc.TaskStatuses(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	return s.page(c, "tasks", "org", "Background tasks", struct {
		Tasks []opsched.TaskStatus
		Now   time.Time
	}{ts, time.Now()})
}

// filterQuery encodes the non-empty values as a query string.
func filterQuery(vals map[string]string) string {
	v := url.Values{}
	for k, val := range vals {
		if val != "" {
			v.Set(k, val)
		}
	}
	return v.Encode()
}
