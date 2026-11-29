// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/spectrum-labs-tech/araldo/internal/model"
)

// Mail accounts, newsletter issues and their deliveries (ADR 0024).

// Mail connections (ADR 0024 decision 3, amended).

const mailConnectionCols = `c.id, c.org_id, c.livemode, c.provider, c.name, c.settings, c.credentials, c.legacy_aad, c.status,
	c.status_note, c.created_at, (SELECT count(*) FROM mail_accounts m WHERE m.org_id = c.org_id AND m.connection_id = c.id)`

func scanMailConnection(r pgx.Row) (*model.MailConnection, error) {
	var c model.MailConnection
	err := r.Scan(&c.ID, &c.OrgID, &c.Livemode, &c.Provider, &c.Name, &c.Settings, &c.Credentials, &c.LegacyAAD, &c.Status,
		&c.StatusNote, &c.CreatedAt, &c.Senders)
	if err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

// CreateMailConnection stores a new connection.
func (s *Store) CreateMailConnection(ctx context.Context, c *model.MailConnection) error {
	if c.Settings == nil {
		c.Settings = map[string]string{}
	}
	return mapErr(s.q.QueryRow(ctx, `INSERT INTO mail_connections (id, org_id, livemode, provider, name, settings, credentials, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING created_at`, c.ID, c.OrgID, c.Livemode, c.Provider, c.Name, c.Settings,
		c.Credentials, c.Status).Scan(&c.CreatedAt))
}

// MailConnection returns one of an org's connections.
func (s *Store) MailConnection(ctx context.Context, orgID, id uuid.UUID) (*model.MailConnection, error) {
	return scanMailConnection(s.q.QueryRow(ctx, `SELECT `+mailConnectionCols+` FROM mail_connections c WHERE c.org_id = $1 AND c.id = $2`, orgID, id))
}

// MailConnections lists an org's connections in a mode, with how many
// senders use each.
func (s *Store) MailConnections(ctx context.Context, orgID uuid.UUID, livemode bool) ([]*model.MailConnection, error) {
	rows, err := s.q.Query(ctx, `SELECT `+mailConnectionCols+` FROM mail_connections c WHERE c.org_id = $1 AND c.livemode = $2
		ORDER BY c.provider, c.name, c.id`, orgID, livemode)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*model.MailConnection, error) { return scanMailConnection(r) })
}

// RenameMailConnection changes a connection's name.
func (s *Store) RenameMailConnection(ctx context.Context, orgID, id uuid.UUID, name string) error {
	return s.execOne(ctx, `UPDATE mail_connections SET name = $3, updated_at = now() WHERE org_id = $1 AND id = $2`, orgID, id, name)
}

// SetMailConnectionCredentials replaces a connection's credentials, sealed
// for the connection itself, and marks it and its senders active.
func (s *Store) SetMailConnectionCredentials(ctx context.Context, orgID, id uuid.UUID, settings map[string]string, sealed []byte) error {
	if settings == nil {
		settings = map[string]string{}
	}
	if err := s.execOne(ctx, `UPDATE mail_connections SET settings = $3, credentials = $4, legacy_aad = false, status = 'active',
		status_note = '', updated_at = now() WHERE org_id = $1 AND id = $2`, orgID, id, settings, sealed); err != nil {
		return err
	}
	_, err := s.q.Exec(ctx, `UPDATE mail_accounts SET status = 'active', status_note = '', updated_at = now()
		WHERE org_id = $1 AND connection_id = $2`, orgID, id)
	return mapErr(err)
}

// SetMailConnectionStatus records whether a connection's credentials still
// work, on it and on every sender that uses it.
func (s *Store) SetMailConnectionStatus(ctx context.Context, orgID, id uuid.UUID, status model.ConnectionStatus, note string) error {
	if err := s.execOne(ctx, `UPDATE mail_connections SET status = $3, status_note = $4, updated_at = now() WHERE org_id = $1 AND id = $2`,
		orgID, id, status, note); err != nil {
		return err
	}
	_, err := s.q.Exec(ctx, `UPDATE mail_accounts SET status = $3, status_note = $4, updated_at = now() WHERE org_id = $1 AND connection_id = $2`,
		orgID, id, status, note)
	return mapErr(err)
}

// DeleteMailConnection forgets a connection. One a sender uses is
// ErrReferenced.
func (s *Store) DeleteMailConnection(ctx context.Context, orgID, id uuid.UUID) error {
	return s.execOne(ctx, `DELETE FROM mail_connections WHERE org_id = $1 AND id = $2`, orgID, id)
}

// AdoptMailAccounts gives each of an org's senders in a mode that has no
// connection (connected before connections existed, or by the release
// before them) one of its own: the sender's ID, provider, settings,
// credentials (still sealed for the sender: legacy_aad) and status.
// accountID narrows it to one sender. Senders are few, so this is one
// plain statement.
func (s *Store) AdoptMailAccounts(ctx context.Context, orgID uuid.UUID, livemode bool, accountID *uuid.UUID) error {
	_, err := s.q.Exec(ctx, `WITH orphans AS (
			SELECT id, org_id, livemode, provider, name, settings, credentials, status, status_note, created_at FROM mail_accounts
			WHERE org_id = $1 AND livemode = $2 AND connection_id IS NULL AND ($3::uuid IS NULL OR id = $3)
		), made AS (
			INSERT INTO mail_connections (id, org_id, livemode, provider, name, settings, credentials, legacy_aad, status, status_note, created_at)
			SELECT id, org_id, livemode, provider, initcap(provider) || ': ' || name, settings, credentials, true, status, status_note, created_at
			FROM orphans ON CONFLICT (id) DO NOTHING
		)
		UPDATE mail_accounts m SET connection_id = m.id FROM orphans o WHERE m.org_id = o.org_id AND m.id = o.id AND m.connection_id IS NULL`,
		orgID, livemode, accountID)
	return mapErr(err)
}

// ConnectionSenders lists the senders that use a connection.
func (s *Store) ConnectionSenders(ctx context.Context, orgID, connectionID uuid.UUID) ([]*model.MailAccount, error) {
	rows, err := s.q.Query(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE org_id = $1 AND connection_id = $2
		ORDER BY brand_id, from_email, id`, orgID, connectionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*model.MailAccount, error) { return scanMailAccount(r) })
}

// SetMailAccountCredentials replaces a sender's copy of its connection's
// credentials, which the release before connections reads.
func (s *Store) SetMailAccountCredentials(ctx context.Context, orgID, id uuid.UUID, settings map[string]string, sealed []byte) error {
	if settings == nil {
		settings = map[string]string{}
	}
	return s.execOne(ctx, `UPDATE mail_accounts SET settings = $3, credentials = $4, updated_at = now() WHERE org_id = $1 AND id = $2`,
		orgID, id, settings, sealed)
}

// Mail accounts (senders).

const mailAccountCols = `id, org_id, brand_id, livemode, connection_id, provider, external_id, name, from_name, from_email, reply_to,
	default_audiences, settings, credentials, status, status_note, created_at`

func scanMailAccount(r pgx.Row) (*model.MailAccount, error) {
	var m model.MailAccount
	err := r.Scan(&m.ID, &m.OrgID, &m.BrandID, &m.Livemode, &m.ConnectionID, &m.Provider, &m.ExternalID, &m.Name, &m.FromName, &m.FromEmail,
		&m.ReplyTo, &m.DefaultAudiences, &m.Settings, &m.Credentials, &m.Status, &m.StatusNote, &m.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &m, nil
}

// CreateMailAccount stores a new account. The same provider account and
// sender on the same brand and mode is ErrConflict.
func (s *Store) CreateMailAccount(ctx context.Context, m *model.MailAccount) error {
	if m.Settings == nil {
		m.Settings = map[string]string{}
	}
	return mapErr(s.q.QueryRow(ctx, `INSERT INTO mail_accounts (id, org_id, brand_id, livemode, connection_id, provider, external_id, name,
		from_name, from_email, reply_to, default_audiences, settings, credentials, status, status_note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING created_at`,
		m.ID, m.OrgID, m.BrandID, m.Livemode, m.ConnectionID, m.Provider, m.ExternalID, m.Name, m.FromName, m.FromEmail, m.ReplyTo,
		nonNilStrings(m.DefaultAudiences), m.Settings, m.Credentials, m.Status, m.StatusNote).Scan(&m.CreatedAt))
}

// MailAccount returns one of an org's mail accounts.
func (s *Store) MailAccount(ctx context.Context, orgID, id uuid.UUID) (*model.MailAccount, error) {
	return scanMailAccount(s.q.QueryRow(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE org_id = $1 AND id = $2`, orgID, id))
}

// MailAccounts lists an org's mail accounts in a mode, optionally for one
// brand.
func (s *Store) MailAccounts(ctx context.Context, orgID uuid.UUID, livemode bool, brandID *uuid.UUID) ([]*model.MailAccount, error) {
	rows, err := s.q.Query(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE org_id = $1 AND livemode = $2
		AND ($3::uuid IS NULL OR brand_id = $3) ORDER BY brand_id, provider, name, id`, orgID, livemode, brandID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*model.MailAccount, error) { return scanMailAccount(r) })
}

// UpdateMailAccount changes an account's sender and default audiences.
func (s *Store) UpdateMailAccount(ctx context.Context, m *model.MailAccount) error {
	return s.execOne(ctx, `UPDATE mail_accounts SET from_name = $3, from_email = $4, reply_to = $5, default_audiences = $6, updated_at = now()
		WHERE org_id = $1 AND id = $2`, m.OrgID, m.ID, m.FromName, m.FromEmail, m.ReplyTo, nonNilStrings(m.DefaultAudiences))
}

// SetMailAccountStatus records whether an account can be used, and why not.
func (s *Store) SetMailAccountStatus(ctx context.Context, orgID, id uuid.UUID, status model.ConnectionStatus, note string) error {
	return s.execOne(ctx, `UPDATE mail_accounts SET status = $3, status_note = $4, updated_at = now() WHERE org_id = $1 AND id = $2`,
		orgID, id, status, note)
}

// OpenNewsletterDeliveries counts an account's deliveries that may still be sent.
func (s *Store) OpenNewsletterDeliveries(ctx context.Context, orgID, accountID uuid.UUID) (int, error) {
	var n int
	err := s.q.QueryRow(ctx, `SELECT count(*) FROM newsletter_deliveries WHERE org_id = $1 AND mail_account_id = $2
		AND status IN ('held', 'queued', 'handed_off')`, orgID, accountID).Scan(&n)
	return n, err
}

// DeleteMailAccount forgets an account. Its past deliveries keep their
// results, without the account.
func (s *Store) DeleteMailAccount(ctx context.Context, orgID, id uuid.UUID) error {
	return s.execOne(ctx, `DELETE FROM mail_accounts WHERE org_id = $1 AND id = $2`, orgID, id)
}

// Issues.

const issueCols = `id, org_id, brand_id, livemode, subject, preview_text, body, template_id, template_version, data, status, send_at, approval_needed, reviewed_by_user,
	reviewed_by_key, reviewed_at, review_note, created_by_user, created_by_key, created_at, updated_at`

func scanIssue(r pgx.Row) (*model.Issue, error) {
	var is model.Issue
	var data []byte
	err := r.Scan(&is.ID, &is.OrgID, &is.BrandID, &is.Livemode, &is.Subject, &is.PreviewText, &is.Body, &is.TemplateID,
		&is.TemplateVersion, &data, &is.Status, &is.SendAt,
		&is.ApprovalNeeded, &is.ReviewedByUser, &is.ReviewedByKey, &is.ReviewedAt, &is.ReviewNote, &is.CreatedByUser, &is.CreatedByKey,
		&is.CreatedAt, &is.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	is.Data = data
	return &is, nil
}

// issueData is an issue's template data for a jsonb column: NULL when it
// has none.
func issueData(is *model.Issue) any {
	if len(is.Data) == 0 {
		return nil
	}
	return is.Data
}

const deliveryCols = `id, org_id, issue_id, mail_account_id, livemode, provider, account_name, audiences, status, handoff_at, attempts,
	campaign_id, last_error, sent_at, recipients, delivered, opens, clicks, unsubscribes, bounces, complaints, results_read_at,
	next_read_at, updated_at`

func scanDelivery(r pgx.Row) (*model.IssueDelivery, error) {
	var d model.IssueDelivery
	res := &d.Results
	err := r.Scan(&d.ID, &d.OrgID, &d.IssueID, &d.MailAccountID, &d.Livemode, &d.Provider, &d.AccountName, &d.Audiences, &d.Status,
		&d.HandoffAt, &d.Attempts, &d.CampaignID, &d.LastError, &d.SentAt, &res.Recipients, &res.Delivered, &res.Opens, &res.Clicks,
		&res.Unsubscribes, &res.Bounces, &res.Complaints, &d.ResultsReadAt, &d.NextReadAt, &d.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &d, nil
}

func collectDeliveries(rows pgx.Rows, err error) ([]*model.IssueDelivery, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*model.IssueDelivery, error) { return scanDelivery(r) })
}

// CreateIssue stores an issue with its deliveries and media.
func (s *Store) CreateIssue(ctx context.Context, is *model.Issue) error {
	if err := s.q.QueryRow(ctx, `INSERT INTO newsletter_issues (id, org_id, brand_id, livemode, subject, preview_text, body, template_id,
		template_version, data, status, send_at, approval_needed, created_by_user, created_by_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING created_at, updated_at`, is.ID, is.OrgID, is.BrandID, is.Livemode, is.Subject, is.PreviewText, is.Body, is.TemplateID,
		is.TemplateVersion, issueData(is), is.Status, is.SendAt, is.ApprovalNeeded, is.CreatedByUser, is.CreatedByKey).
		Scan(&is.CreatedAt, &is.UpdatedAt); err != nil {
		return mapErr(err)
	}
	return s.replaceIssueParts(ctx, is)
}

// replaceIssueParts rewrites an issue's deliveries and media.
func (s *Store) replaceIssueParts(ctx context.Context, is *model.Issue) error {
	if _, err := s.q.Exec(ctx, `DELETE FROM newsletter_deliveries WHERE org_id = $1 AND issue_id = $2`, is.OrgID, is.ID); err != nil {
		return mapErr(err)
	}
	for i := range is.Deliveries {
		d := &is.Deliveries[i]
		if d.Audiences == nil {
			d.Audiences = []model.Audience{}
		}
		if _, err := s.q.Exec(ctx, `INSERT INTO newsletter_deliveries (id, org_id, issue_id, mail_account_id, livemode, provider, account_name,
			audiences, status) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, d.ID, is.OrgID, is.ID, d.MailAccountID, is.Livemode, d.Provider,
			d.AccountName, d.Audiences, d.Status); err != nil {
			return mapErr(err)
		}
	}
	if _, err := s.q.Exec(ctx, `DELETE FROM newsletter_media WHERE org_id = $1 AND issue_id = $2`, is.OrgID, is.ID); err != nil {
		return mapErr(err)
	}
	for _, m := range is.Media {
		if _, err := s.q.Exec(ctx, `INSERT INTO newsletter_media (org_id, issue_id, media_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			is.OrgID, is.ID, m); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// UpdateIssue rewrites a draft's content, deliveries and media.
func (s *Store) UpdateIssue(ctx context.Context, is *model.Issue) error {
	if err := s.execOne(ctx, `UPDATE newsletter_issues SET subject = $3, preview_text = $4, body = $5, send_at = $6, template_id = $7,
		template_version = $8, data = $9, updated_at = now() WHERE org_id = $1 AND id = $2`, is.OrgID, is.ID, is.Subject, is.PreviewText,
		is.Body, is.SendAt, is.TemplateID, is.TemplateVersion, issueData(is)); err != nil {
		return err
	}
	return s.replaceIssueParts(ctx, is)
}

// Issue returns one of an org's issues with its deliveries and media.
func (s *Store) Issue(ctx context.Context, orgID, id uuid.UUID) (*model.Issue, error) {
	var out *model.Issue
	err := s.snapshot(ctx, func(tx *Store) error {
		is, err := scanIssue(tx.q.QueryRow(ctx, `SELECT `+issueCols+` FROM newsletter_issues WHERE org_id = $1 AND id = $2`, orgID, id))
		if err != nil {
			return err
		}
		out = is
		return tx.attachIssueParts(ctx, orgID, []*model.Issue{is})
	})
	return out, err
}

// LockIssue reads an issue, with its parts, locking its row for the rest
// of the transaction.
func (s *Store) LockIssue(ctx context.Context, orgID, id uuid.UUID) (*model.Issue, error) {
	is, err := scanIssue(s.q.QueryRow(ctx, `SELECT `+issueCols+` FROM newsletter_issues WHERE org_id = $1 AND id = $2 FOR UPDATE`, orgID, id))
	if err != nil {
		return nil, err
	}
	return is, s.attachIssueParts(ctx, orgID, []*model.Issue{is})
}

// IssueFilter narrows a listing.
type IssueFilter struct {
	BrandID *uuid.UUID
	Status  model.IssueStatus
	// Query keeps issues whose subject contains it (case insensitive).
	Query string
}

// issueWhere is the condition for f, its arguments from $3 ($1 is the org
// and $2 the mode). withStatus false leaves the status out, for counting
// by status.
func issueWhere(f IssueFilter, withStatus bool) (string, []any) {
	status := ""
	if withStatus {
		status = string(f.Status)
	}
	pattern := ""
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern = "%" + likeEscaper.Replace(q) + "%"
	}
	return ` WHERE org_id = $1 AND livemode = $2 AND ($3::uuid IS NULL OR brand_id = $3) AND ($4 = '' OR status = $4)
		AND ($5 = '' OR subject ILIKE $5)`, []any{f.BrandID, status, pattern}
}

// IssueCountCap is the most issues IssueStatusCounts counts.
const IssueCountCap = PostCountCap

// IssueStatusCounts counts the issues f matches, ignoring its status, by
// status: of the newest IssueCountCap+1 at most, so the count stays cheap.
func (s *Store) IssueStatusCounts(ctx context.Context, orgID uuid.UUID, livemode bool, f IssueFilter) (map[model.IssueStatus]int, error) {
	cond, fargs := issueWhere(f, false)
	rows, err := s.q.Query(ctx, `SELECT status, count(*) FROM (SELECT status FROM newsletter_issues`+cond+
		fmt.Sprintf(` ORDER BY id DESC LIMIT %d) m GROUP BY status`, IssueCountCap+1), append([]any{orgID, livemode}, fargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[model.IssueStatus]int{}
	for rows.Next() {
		var st model.IssueStatus
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// Issues lists issues newest first.
func (s *Store) Issues(ctx context.Context, orgID uuid.UUID, livemode bool, f IssueFilter, page Page) ([]*model.Issue, bool, error) {
	var out []*model.Issue
	var more bool
	err := s.snapshot(ctx, func(tx *Store) error {
		cond, fargs := issueWhere(f, true)
		where, order, extra := pageClause(page, "id", 3+len(fargs))
		rows, err := tx.q.Query(ctx, `SELECT `+issueCols+` FROM newsletter_issues`+cond+where+order,
			append(append([]any{orgID, livemode}, fargs...), extra...)...)
		if err != nil {
			return err
		}
		issues, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*model.Issue, error) { return scanIssue(r) })
		if err != nil {
			return err
		}
		out, more = trimPage(page, issues)
		return tx.attachIssueParts(ctx, orgID, out)
	})
	return out, more, err
}

func (s *Store) attachIssueParts(ctx context.Context, orgID uuid.UUID, issues []*model.Issue) error {
	if len(issues) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(issues))
	byID := map[uuid.UUID]*model.Issue{}
	for i, is := range issues {
		ids[i], byID[is.ID] = is.ID, is
		is.Deliveries, is.Media = nil, nil
	}
	ds, err := collectDeliveries(s.q.Query(ctx, `SELECT `+deliveryCols+` FROM newsletter_deliveries WHERE org_id = $1 AND issue_id = ANY($2)
		ORDER BY issue_id, account_name, id`, orgID, ids))
	if err != nil {
		return err
	}
	for _, d := range ds {
		is := byID[d.IssueID]
		is.Deliveries = append(is.Deliveries, *d)
	}
	rows, err := s.q.Query(ctx, `SELECT issue_id, media_id FROM newsletter_media WHERE org_id = $1 AND issue_id = ANY($2) ORDER BY issue_id, media_id`,
		orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID, mediaID uuid.UUID
		if err := rows.Scan(&issueID, &mediaID); err != nil {
			return err
		}
		byID[issueID].Media = append(byID[issueID].Media, mediaID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = s.q.Query(ctx, `SELECT issue_id, source, clicks, unique_clicks, as_of, updated_at FROM newsletter_reported_results
		WHERE org_id = $1 AND issue_id = ANY($2) ORDER BY issue_id, source`, orgID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID uuid.UUID
		var r model.ReportedResults
		if err := rows.Scan(&issueID, &r.Source, &r.Clicks, &r.UniqueClicks, &r.AsOf, &r.UpdatedAt); err != nil {
			return err
		}
		byID[issueID].Reported = append(byID[issueID].Reported, r)
	}
	return rows.Err()
}

// SaveReportedResults stores an issue's results from one source, replacing
// what that source reported before unless that was counted later. It
// reports whether anything changed: false for an older count, or the same
// one again.
func (s *Store) SaveReportedResults(ctx context.Context, orgID, issueID uuid.UUID, r model.ReportedResults) (bool, error) {
	tag, err := s.q.Exec(ctx, `INSERT INTO newsletter_reported_results (org_id, issue_id, source, clicks, unique_clicks, as_of)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (org_id, issue_id, source) DO UPDATE SET clicks = EXCLUDED.clicks, unique_clicks = EXCLUDED.unique_clicks,
			as_of = EXCLUDED.as_of, updated_at = now()
		WHERE newsletter_reported_results.as_of <= EXCLUDED.as_of
			AND (newsletter_reported_results.clicks, newsletter_reported_results.unique_clicks, newsletter_reported_results.as_of)
				IS DISTINCT FROM (EXCLUDED.clicks, EXCLUDED.unique_clicks, EXCLUDED.as_of)`,
		orgID, issueID, r.Source, r.Clicks, r.UniqueClicks, r.AsOf)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteReportedResults removes one source's results from an issue,
// reporting whether there were any.
func (s *Store) DeleteReportedResults(ctx context.Context, orgID, issueID uuid.UUID, source string) (bool, error) {
	tag, err := s.q.Exec(ctx, `DELETE FROM newsletter_reported_results WHERE org_id = $1 AND issue_id = $2 AND source = $3`,
		orgID, issueID, source)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// SetIssueSchedule sets an issue's status, send time and whether it needs
// approval.
func (s *Store) SetIssueSchedule(ctx context.Context, orgID, id uuid.UUID, status model.IssueStatus, sendAt *time.Time, approvalNeeded bool) error {
	return s.execOne(ctx, `UPDATE newsletter_issues SET status = $3, send_at = $4, approval_needed = $5, updated_at = now()
		WHERE org_id = $1 AND id = $2`, orgID, id, status, sendAt, approvalNeeded)
}

// SetIssueStatus records an issue's status.
func (s *Store) SetIssueStatus(ctx context.Context, orgID, id uuid.UUID, status model.IssueStatus) error {
	return s.execOne(ctx, `UPDATE newsletter_issues SET status = $3, updated_at = now() WHERE org_id = $1 AND id = $2`, orgID, id, status)
}

// ReviewIssue records who approved or rejected an issue, and sets its status.
func (s *Store) ReviewIssue(ctx context.Context, orgID, id uuid.UUID, userID, keyID *uuid.UUID, status model.IssueStatus, note string, at time.Time) error {
	return s.execOne(ctx, `UPDATE newsletter_issues SET status = $3, reviewed_by_user = $4, reviewed_by_key = $5, reviewed_at = $6, review_note = $7,
		updated_at = now() WHERE org_id = $1 AND id = $2`, orgID, id, status, userID, keyID, at, note)
}

// SetDeliveries moves an issue's deliveries in one of from to status to,
// with a hand-off time (nil clears it), and returns how many moved.
func (s *Store) SetDeliveries(ctx context.Context, orgID, issueID uuid.UUID, from []model.DeliveryStatus, to model.DeliveryStatus, handoffAt *time.Time) (int64, error) {
	tag, err := s.q.Exec(ctx, `UPDATE newsletter_deliveries SET status = $4, handoff_at = $5, lease_owner = NULL, lease_until = NULL, updated_at = now()
		WHERE org_id = $1 AND issue_id = $2 AND status = ANY($3)`, orgID, issueID, deliveryStatuses(from), to, handoffAt)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func deliveryStatuses(ss []model.DeliveryStatus) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = string(s)
	}
	return out
}

// ResetDeliveries returns an issue's open deliveries to draft, forgetting
// their campaigns and attempts.
func (s *Store) ResetDeliveries(ctx context.Context, orgID, issueID uuid.UUID) error {
	_, err := s.q.Exec(ctx, `UPDATE newsletter_deliveries SET status = 'draft', handoff_at = NULL, lease_owner = NULL, lease_until = NULL, attempts = 0,
		campaign_id = '', last_error = '', next_read_at = NULL, updated_at = now()
		WHERE org_id = $1 AND issue_id = $2 AND (status IN ('draft', 'held', 'queued', 'handed_off') OR (status = 'failed' AND campaign_id = ''))`, orgID, issueID)
	return err
}

// StopCampaign records that a handed-off delivery's campaign was removed
// at its provider: the delivery moves to status to (queued again with
// handoffAt, or canceled), its campaign forgotten. It is ErrNotFound if
// the delivery was not handed off.
func (s *Store) StopCampaign(ctx context.Context, orgID, id uuid.UUID, to model.DeliveryStatus, handoffAt *time.Time) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET status = $3, handoff_at = $4, campaign_id = '', last_error = '', next_read_at = NULL,
		updated_at = now() WHERE org_id = $1 AND id = $2 AND status = 'handed_off'`, orgID, id, to, handoffAt)
}

// FlagDelivery marks a handed-off delivery as needing someone to look at
// its provider, and why. It is ErrNotFound if it was not handed off.
func (s *Store) FlagDelivery(ctx context.Context, orgID, id uuid.UUID, why string) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET status = 'needs_attention', last_error = $3, next_read_at = NULL, updated_at = now()
		WHERE org_id = $1 AND id = $2 AND status = 'handed_off'`, orgID, id, why)
}

// HandoffInFlight reports whether one of an issue's deliveries is being
// handed to its provider right now.
func (s *Store) HandoffInFlight(ctx context.Context, orgID, issueID uuid.UUID, now time.Time) (bool, error) {
	var busy bool
	err := s.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM newsletter_deliveries WHERE org_id = $1 AND issue_id = $2 AND status = 'queued'
		AND lease_until > $3)`, orgID, issueID, now).Scan(&busy)
	return busy, err
}

// ClaimDueHandoffs takes queued deliveries of providers the caller can
// send through whose hand-off is due, in one org or (orgID nil) every
// org but suspended ones (ADR 0031): each is leased to owner, and counts an
// attempt.
func (s *Store) ClaimDueHandoffs(ctx context.Context, orgID *uuid.UUID, owner string, providers []string, now time.Time, lease time.Duration,
	limit int) ([]*model.IssueDelivery, error) {
	return collectDeliveries(s.q.Query(ctx, `UPDATE newsletter_deliveries SET lease_owner = $6, lease_until = $3, attempts = attempts + 1, updated_at = now()
		WHERE id IN (
			SELECT id FROM newsletter_deliveries WHERE status = 'queued' AND handoff_at <= $2 AND (lease_until IS NULL OR lease_until <= $2)
				AND ($1::uuid IS NULL OR org_id = $1) AND provider = ANY($5)
				AND NOT EXISTS (SELECT 1 FROM orgs WHERE orgs.id = newsletter_deliveries.org_id AND orgs.status = 'suspended')
			ORDER BY handoff_at LIMIT $4 FOR UPDATE SKIP LOCKED)
		RETURNING `+deliveryCols, orgID, now, now.Add(lease), limit, providers, owner))
}

// ExtendHandoffLease keeps owner's lease on a delivery it is handing off.
// It is ErrNotFound if owner no longer holds it.
func (s *Store) ExtendHandoffLease(ctx context.Context, orgID, id uuid.UUID, owner string, until time.Time) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET lease_until = $4 WHERE org_id = $1 AND id = $2 AND status = 'queued'
		AND lease_owner = $3`, orgID, id, owner, until)
}

// HandoffTaken reports whether another worker took a delivery's hand-off
// over from owner: it holds the lease now, or recorded campaignID.
func (s *Store) HandoffTaken(ctx context.Context, orgID, id uuid.UUID, owner, campaignID string) (bool, error) {
	var taken bool
	err := s.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM newsletter_deliveries WHERE org_id = $1 AND id = $2
		AND ((lease_owner IS NOT NULL AND lease_owner <> $3) OR campaign_id = $4))`, orgID, id, owner, campaignID).Scan(&taken)
	return taken, err
}

// DeliveryHandedOff records a delivery's campaign at its provider. It is
// ErrNotFound if the delivery stopped being queued meanwhile, or owner no
// longer holds its lease.
//
// sendAt is the send time the campaign was scheduled for: if the issue was
// moved meanwhile, it is ErrNotFound too, and the campaign is stale.
func (s *Store) DeliveryHandedOff(ctx context.Context, orgID, id uuid.UUID, owner, campaignID string, nextRead, sendAt time.Time) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries d SET status = 'handed_off', campaign_id = $3, next_read_at = $4, lease_owner = NULL,
		lease_until = NULL, last_error = '', updated_at = now() FROM newsletter_issues i
		WHERE i.org_id = d.org_id AND i.id = d.issue_id AND i.send_at = $5
		AND d.org_id = $1 AND d.id = $2 AND d.status = 'queued' AND d.lease_owner = $6`, orgID, id, campaignID, nextRead, sendAt, owner)
}

// RetryHandoff keeps a delivery queued, to be tried again at next. The
// lease is released: a delivery waiting to retry is not being handed off,
// and its issue can be moved or canceled meanwhile. It is ErrNotFound if
// owner no longer holds the lease.
func (s *Store) RetryHandoff(ctx context.Context, orgID, id uuid.UUID, owner, lastError string, next time.Time) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET handoff_at = $3, lease_owner = NULL, lease_until = NULL, last_error = $4, updated_at = now()
		WHERE org_id = $1 AND id = $2 AND status = 'queued' AND lease_owner = $5`, orgID, id, next, lastError, owner)
}

// EndDelivery sets the final status, and why, of a delivery owner is
// handing off. It is ErrNotFound if owner no longer holds the lease.
func (s *Store) EndDelivery(ctx context.Context, orgID, id uuid.UUID, owner string, status model.DeliveryStatus, lastError string) error {
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET status = $3, last_error = $4, lease_owner = NULL, lease_until = NULL, next_read_at = NULL,
		updated_at = now() WHERE org_id = $1 AND id = $2 AND status = 'queued' AND lease_owner = $5`, orgID, id, status, lastError, owner)
}

// ClaimDueDeliveryReads takes handed-off and sent deliveries of providers
// the caller can read that are due a look, pushing the next look back by
// lease.
func (s *Store) ClaimDueDeliveryReads(ctx context.Context, orgID *uuid.UUID, providers []string, now time.Time, lease time.Duration, limit int) ([]*model.IssueDelivery, error) {
	return collectDeliveries(s.q.Query(ctx, `UPDATE newsletter_deliveries SET next_read_at = $3 WHERE id IN (
			SELECT id FROM newsletter_deliveries WHERE status IN ('handed_off', 'sent') AND next_read_at <= $2
				AND ($1::uuid IS NULL OR org_id = $1) AND provider = ANY($5)
			ORDER BY next_read_at LIMIT $4 FOR UPDATE SKIP LOCKED)
		RETURNING `+deliveryCols, orgID, now, now.Add(lease), limit, providers))
}

// SaveDeliveryRead records what the provider said: the delivery's status,
// when it was sent, its results, and when to look next (nil: never).
func (s *Store) SaveDeliveryRead(ctx context.Context, d *model.IssueDelivery, readAt time.Time) error {
	r := d.Results
	return s.execOne(ctx, `UPDATE newsletter_deliveries SET status = $3, sent_at = $4, recipients = $5, delivered = $6, opens = $7, clicks = $8,
		unsubscribes = $9, bounces = $10, complaints = $11, results_read_at = $12, next_read_at = $13, last_error = $14, updated_at = now()
		WHERE org_id = $1 AND id = $2`, d.OrgID, d.ID, d.Status, d.SentAt, r.Recipients, r.Delivered, r.Opens, r.Clicks, r.Unsubscribes,
		r.Bounces, r.Complaints, readAt, d.NextReadAt, d.LastError)
}
