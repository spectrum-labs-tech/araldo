// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/email"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/newsletter"
	"github.com/spectrum-labs-tech/araldo/internal/platform"
)

// IssueProblem is something that would make an issue fail when it is
// handed off to a provider.
type IssueProblem struct {
	// Account names the sender it concerns, or is empty for the issue.
	Account string
	Message string
	// Unchecked: the provider could not be asked, so this is not known to
	// be a problem. It never stops an approval.
	Unchecked bool
}

// checkTimeout bounds asking every provider about an issue, so a slow one
// cannot hold up a page or an approval for long.
const checkTimeout = 10 * time.Second

// CheckIssue asks each of an issue's providers whether its delivery would
// go: the sender is connected, the provider takes its key, the audiences
// still exist there, and the issue still renders. Saving the issue checked
// these once; this finds what changed since, while someone is looking,
// rather than at hand-off when nobody is.
func (s *Service) CheckIssue(ctx context.Context, a Actor, issueID uuid.UUID) ([]IssueProblem, error) {
	is, err := s.Issue(ctx, a, issueID)
	if err != nil {
		return nil, err
	}
	return s.checkIssue(ctx, is)
}

func (s *Service) checkIssue(ctx context.Context, is *model.Issue) ([]IssueProblem, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	b, err := s.store.Brand(ctx, is.OrgID, is.BrandID)
	if err != nil {
		return nil, err
	}
	var out []IssueProblem
	if len(is.Deliveries) == 0 {
		out = append(out, IssueProblem{Message: "It goes through no sender. Back to draft and choose one."})
	}
	for _, d := range is.Deliveries {
		switch d.Status {
		case model.DeliveryDraft, model.DeliveryHeld, model.DeliveryQueued:
		default: // handed off or finished: past checking
			continue
		}
		out = append(out, s.checkDelivery(ctx, b, is, d)...)
	}
	return out, nil
}

func (s *Service) checkDelivery(ctx context.Context, b *model.Brand, is *model.Issue, d model.IssueDelivery) []IssueProblem {
	if d.MailAccountID == nil {
		return []IssueProblem{{Message: "One of its senders was deleted. Back to draft and choose another."}}
	}
	ma, err := s.store.MailAccount(ctx, is.OrgID, *d.MailAccountID)
	if err != nil {
		return []IssueProblem{{Message: "One of its senders was deleted. Back to draft and choose another."}}
	}
	problem := func(unchecked bool, format string, args ...any) []IssueProblem {
		return []IssueProblem{{Account: ma.Name, Message: fmt.Sprintf(format, args...), Unchecked: unchecked}}
	}
	if ma.Status != model.ConnectionActive {
		return problem(false, "The sender needs connecting again: %s", statusNote(ma.StatusNote))
	}
	m, creds, err := s.mailerFor(ctx, ma)
	if err != nil {
		e := apperr.As(err)
		return problem(e.Kind == apperr.KindUnavailable, "%s", e.Message)
	}
	if _, err := s.renderIssue(ctx, b, is.Livemode, is.ID, newsletter.Issue{Subject: is.Subject, PreviewText: is.PreviewText, Body: is.Body},
		ma.Provider, m.Unsubscribe()); err != nil {
		return problem(false, "It no longer renders: %s", err)
	}
	have, err := m.Audiences(ctx, creds)
	if err != nil {
		s.flagRevoked(ctx, ma, err)
		if platform.KindOf(err) == platform.AuthRevoked {
			return problem(false, "%s refused the key. Replace it on the mail connection.", m.Name())
		}
		return problem(true, "Could not reach %s to check the audiences; it may be fine.", m.Name())
	}
	if gone := missingAudiences(d.Audiences, have); len(gone) > 0 {
		return problem(false, "%s no longer has %s. Back to draft and choose again.", m.Name(), strings.Join(gone, ", "))
	}
	return nil
}

// missingAudiences are the names of the audiences in want the provider no
// longer lists in have.
func missingAudiences(want []model.Audience, have []email.Audience) []string {
	there := map[string]bool{}
	for _, h := range have {
		there[h.ID] = true
	}
	var gone []string
	for _, w := range want {
		if !there[w.ID] {
			gone = append(gone, audienceName(w))
		}
	}
	return gone
}

func audienceName(a model.Audience) string {
	if a.Name != "" {
		return fmt.Sprintf("%q", a.Name)
	}
	return fmt.Sprintf("audience %q", a.ID)
}

func statusNote(note string) string {
	if note == "" {
		return "it was disconnected."
	}
	return note
}

// blockingProblems is the 422 an approval gets when its issue would fail,
// or nil. Problems that could not be checked do not block.
func blockingProblems(ps []IssueProblem) error {
	var out apperr.Problems
	for _, p := range ps {
		if p.Unchecked {
			continue
		}
		msg := p.Message
		if p.Account != "" {
			msg = p.Account + ": " + msg
		}
		out.Add("issue_not_ready", "deliveries", "%s", msg)
	}
	return out.Err("This issue would fail when it is handed off. Fix what is listed, then approve it.")
}
