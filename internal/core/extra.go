// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/opsched"
	"github.com/spectrum-labs-tech/araldo/internal/store"
)

// ResolveBrand finds a brand by ID ("brand_…") or slug.
func (s *Service) ResolveBrand(ctx context.Context, a Actor, ref string) (*model.Brand, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, apperr.Invalid("brand_required", "brand", "Name a brand by ID or slug.")
	}
	if strings.HasPrefix(ref, string(id.Brand)+"_") {
		bid, err := ParseID(id.Brand, ref, "brand")
		if err != nil {
			return nil, err
		}
		return s.Brand(ctx, a, bid)
	}
	b, err := s.store.BrandBySlug(ctx, a.OrgID, ref)
	if err != nil {
		return nil, notFoundAs(err, notFoundID("brand", ref))
	}
	// Through Brand, for the same permission and org status checks as by ID.
	b, err = s.Brand(ctx, a, b.ID)
	if err != nil && apperr.As(err).Kind == apperr.KindNotFound {
		return nil, notFoundID("brand", ref)
	}
	return b, err
}

// Idempotency (ADR 0005).

// IdempotencyWindow is how long a key is remembered.
const IdempotencyWindow = 24 * time.Hour

// idempotencyAbandoned is how long a key may stay in progress before a
// retry of the same request takes it over: far longer than any request
// runs (the server's timeouts are a minute), so its process is gone.
const idempotencyAbandoned = 5 * time.Minute

// IdempotentReplay is a stored response to replay. Withheld is set, with
// no body, when the response held a secret, which is shown once and never
// stored.
type IdempotentReplay struct {
	Status   int
	Body     []byte
	Withheld bool
}

// ErrSecretWithheld answers a retry of a request whose response held a
// secret: it took effect, and the secret is not kept to be shown again.
var ErrSecretWithheld = apperr.Conflict("idempotency_response_withheld",
	"A request with this Idempotency-Key succeeded, and its response held a secret, which is shown once and not kept. "+
		"Look the object up, and roll or revoke it if the secret was lost.")

// idempotencyOwner is the credential an actor's idempotency keys belong
// to: its API key, or the user token a person acts through (from the CLI
// or MCP). The two are UUIDs from one space, so they share the column.
// Nil for one with neither (the dashboard sends none).
func idempotencyOwner(a Actor) *uuid.UUID {
	if a.KeyID != nil {
		return a.KeyID
	}
	return a.TokenID
}

// BeginIdempotent claims an idempotency key for a request. It returns a
// replay when the key already completed with the same request, and a 409
// when it is in use or was used for a different request.
func (s *Service) BeginIdempotent(ctx context.Context, a Actor, key string, fingerprint []byte) (*IdempotentReplay, error) {
	owner := idempotencyOwner(a)
	if owner == nil {
		return nil, nil
	}
	if len(key) > 255 {
		return nil, apperr.Invalid("idempotency_key_invalid", "Idempotency-Key", "Idempotency keys are at most 255 characters.")
	}
	fingerprint = scopedFingerprint(a, fingerprint)
	now := s.Now()
	rec, claimed, err := s.store.BeginIdempotent(ctx, *owner, key, fingerprint, now, now.Add(-IdempotencyWindow), now.Add(-idempotencyAbandoned))
	if err != nil || claimed {
		return nil, err
	}
	if string(rec.Fingerprint) != string(fingerprint) {
		return nil, apperr.Conflict("idempotency_key_reused", "This Idempotency-Key was used for a different request.")
	}
	if rec.Status != "done" {
		return nil, apperr.Conflict("idempotency_key_in_use", "A request with this Idempotency-Key is still in progress; retry shortly.")
	}
	return &IdempotentReplay{Status: rec.ResponseStatus, Body: rec.ResponseBody, Withheld: rec.ResponseBody == nil}, nil
}

// scopedFingerprint ties a request to the org and mode it ran in. A user
// token picks its org on every request, so the same key and body sent to
// another org is another request (a 409), never a replay of the first
// org's response.
func scopedFingerprint(a Actor, fingerprint []byte) []byte {
	h := sha256.New()
	h.Write(a.OrgID[:])
	if a.Livemode {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	h.Write(fingerprint)
	return h.Sum(nil)
}

// FinishIdempotent stores the response for a claimed key. Only a
// request that took effect (2xx) is kept: an error had no side effects, so
// releasing the key lets a corrected retry run (ADR 0019, as Stripe does).
// withheld keeps the outcome without the body, which held a secret.
func (s *Service) FinishIdempotent(ctx context.Context, a Actor, key string, status int, body []byte, withheld bool) error {
	owner := idempotencyOwner(a)
	if owner == nil {
		return nil
	}
	if status < 200 || status > 299 {
		status = 0
	}
	return s.store.FinishIdempotent(context.WithoutCancel(ctx), *owner, key, status, body, withheld)
}

// Housekeeping tasks (opsched).

// EventRetention is how long events, and their webhook deliveries, are kept.
const EventRetention = 30 * 24 * time.Hour

// Notification retention: read notifications go after
// ReadNotificationRetention, any after NotificationRetention.
const (
	ReadNotificationRetention = 90 * 24 * time.Hour
	NotificationRetention     = 365 * 24 * time.Hour
)

// PruneEvents deletes events past EventRetention in short batches until
// none are left or the task's time runs out, so pruning keeps up however
// many events an install makes.
func (s *Service) PruneEvents(ctx context.Context) (int, error) {
	return s.store.PruneEvents(ctx, s.Now().Add(-EventRetention))
}

// Tasks returns the periodic tasks a worker runs.
func (s *Service) Tasks() []opsched.Task {
	return []opsched.Task{
		{Name: "publish.reclaim", Interval: 30 * time.Second, Run: s.ReclaimLostTargets},
		{Name: "publish.expire", Interval: time.Minute, Run: s.ExpireOverdue},
		{Name: "webhooks.reclaim", Interval: 30 * time.Second, Run: func(ctx context.Context) (int, error) {
			return s.store.ReclaimDeliveries(ctx, s.Now())
		}},
		{Name: "webhooks.disable_failing", Interval: 10 * time.Minute, Run: s.DisableFailingEndpoints},
		{Name: "events.prune", Interval: time.Hour, Timeout: 10 * time.Minute, Run: s.PruneEvents},
		{Name: "requests.prune", Interval: time.Hour, Timeout: 10 * time.Minute, Run: s.PruneAPIRequests},
		{Name: "idempotency.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneIdempotencyKeys(ctx, s.Now().Add(-IdempotencyWindow))
		}},
		{Name: "sessions.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneSessions(ctx, s.Now())
		}},
		{Name: "media.prune", Interval: time.Hour, Run: s.PruneUnusedMedia},
		{Name: "channels.refresh", Interval: time.Hour, Timeout: 10 * time.Minute, Run: s.RefreshTokens},
		{Name: "channels.check", Interval: time.Hour, Timeout: 10 * time.Minute, Run: s.CheckChannels},
		{Name: "passkeys.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PrunePasskeyChallenges(ctx, s.Now())
		}},
		{Name: "reports.mail", Interval: 15 * time.Minute, Timeout: 10 * time.Minute, Run: s.MailReports},
		{Name: "notifications.send", Interval: time.Minute, Timeout: 5 * time.Minute, Run: s.SendNotificationEmails},
		{Name: "notifications.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneNotifications(ctx, s.Now().Add(-ReadNotificationRetention), s.Now().Add(-NotificationRetention))
		}},
		{Name: "password_resets.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PrunePasswordResets(ctx, s.Now().Add(-24*time.Hour))
		}},
		{Name: "sso.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneSSOStates(ctx, s.Now())
		}},
		{Name: "devices.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneDevices(ctx, s.Now().Add(-24*time.Hour))
		}},
		{Name: "user_tokens.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneUserTokens(ctx, s.Now().Add(-UserTokenIdle))
		}},
		{Name: "oauth.prune", Interval: time.Hour, Run: func(ctx context.Context) (int, error) {
			return s.store.PruneOAuthStates(ctx, s.Now().Add(-OAuthStateTTL))
		}},
		{Name: "engagement.collect", Interval: 2 * time.Minute, Timeout: 5 * time.Minute, Run: s.CollectEngagement},
		{Name: "ads.collect", Interval: 10 * time.Minute, Timeout: 5 * time.Minute, Run: s.CollectAds},
		{Name: "analytics.collect", Interval: 10 * time.Minute, Timeout: 5 * time.Minute, Run: s.CollectAnalytics},
		{Name: "newsletters.handoff", Interval: time.Minute, Timeout: 5 * time.Minute, Run: s.HandOffNewsletters},
		{Name: "newsletters.read", Interval: 5 * time.Minute, Timeout: 5 * time.Minute, Run: s.ReadNewsletterResults},
	}
}

// TaskStatuses lists the install's background tasks. Owners see whether
// each runs and fails; only the operator sees the error text, since the
// tasks work across every org and their errors may name another org's
// records or providers.
func (s *Service) TaskStatuses(ctx context.Context, a Actor) ([]opsched.TaskStatus, error) {
	if !a.Can(PermOrgWrite) {
		return nil, apperr.Forbidden("Only owners can see background tasks.")
	}
	if err := a.requireToRead(PermOrgWrite); err != nil {
		return nil, err
	}
	ts, err := s.store.Tasks(ctx)
	if err != nil || a.Operator {
		return ts, err
	}
	for i := range ts {
		ts[i].LastError = ""
	}
	return ts, nil
}

// QueueStats is a publishing queue's counts.
type QueueStats = store.QueueStats

// QueueStats summarizes the actor's publishing queue (its org and mode).
func (s *Service) QueueStats(ctx context.Context, a Actor) (store.QueueStats, error) {
	if err := a.require(PermPostsRead); err != nil {
		return store.QueueStats{}, err
	}
	return s.store.QueueStats(ctx, a.OrgID, a.Livemode, s.Now())
}

// AuditEvents lists the org's audit trail.
func (s *Service) AuditEvents(ctx context.Context, a Actor, page store.Page) ([]model.AuditEvent, bool, error) {
	return s.AuditEventsMatching(ctx, a, AuditFilter{}, page)
}

// AuditFilter narrows the audit log.
type AuditFilter = store.AuditFilter

// AuditEventsMatching lists the audit log newest first, narrowed by f.
func (s *Service) AuditEventsMatching(ctx context.Context, a Actor, f AuditFilter, page store.Page) ([]model.AuditEvent, bool, error) {
	if err := a.require(PermAuditRead); err != nil {
		return nil, false, err
	}
	if len(f.Action) > 100 || len(f.Target) > 200 {
		return nil, false, apperr.Invalid("filter_too_long", "action", "Filter by at most 100 characters of action and 200 of target.")
	}
	return s.store.AuditEvents(ctx, a.OrgID, f, page)
}

// Attempts lists a target's publish attempts.
func (s *Service) Attempts(ctx context.Context, a Actor, targetID uuid.UUID) ([]model.Attempt, error) {
	if err := a.require(PermPostsRead); err != nil {
		return nil, err
	}
	t, err := s.store.Target(ctx, a.OrgID, targetID)
	if err != nil {
		return nil, notFound(err, "post target")
	}
	if t.Livemode != a.Livemode {
		return nil, apperr.NotFound("post target")
	}
	if _, err := s.Post(ctx, a, t.PostID); err != nil {
		return nil, err // a key limited to another brand
	}
	return s.store.Attempts(ctx, a.OrgID, targetID)
}

// Ready reports whether this server can take traffic: the schema is
// current. Once it has been, a database that cannot be reached does not
// make it unready: every pod shares the database, so they would all leave
// the load balancer at once and callers would get its bare error instead
// of Araldo's 503 and Retry-After (degrade, don't collapse).
func (s *Service) Ready(ctx context.Context) error {
	v, dirty, err := s.store.SchemaState(ctx)
	if err != nil {
		if s.schemaSeen.Load() {
			return nil
		}
		return err
	}
	latest, err := store.LatestVersion()
	if err != nil {
		return err
	}
	if err := schemaReady(v, dirty, latest); err != nil {
		return err
	}
	s.schemaSeen.Store(true)
	return nil
}

// schemaReady reports whether a binary whose newest migration is latest
// can serve on schema version v. A newer schema is fine, even one whose
// latest migration failed: migrations work with the release before them
// (ADR 0029), and this one keeps serving while the deploy is retried.
func schemaReady(v uint, dirty bool, latest uint) error {
	if v < latest || v == latest && dirty {
		return errors.New("database schema is not up to date")
	}
	return nil
}
