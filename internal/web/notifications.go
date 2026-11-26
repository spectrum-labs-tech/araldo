// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/api"
	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/core"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
)

// Notifications (ADR 0034): the inbox, and what the person wants to be
// told in their org.

type notificationsData struct {
	Items []*model.Notification
	// Unread shows only notifications not yet read.
	Unread bool
	// Older links the next page, when there is one.
	Older string
}

func (s *Server) notificationsPage(c *reqCtx) error {
	var before *time.Time
	if b := c.r.URL.Query().Get("before"); b != "" {
		t, err := time.Parse(time.RFC3339Nano, b)
		if err != nil {
			return apperr.Invalid("before_invalid", "before", "That page of notifications does not exist.")
		}
		before = &t
	}
	d := notificationsData{Unread: c.r.URL.Query().Get("show") == "unread"}
	items, err := s.svc.Notifications(c.ctx(), c.user.ID, before, d.Unread)
	if err != nil {
		return err
	}
	d.Items = items
	if len(items) == core.NotificationsPage {
		v := url.Values{"before": {items[len(items)-1].CreatedAt.UTC().Format(time.RFC3339Nano)}}
		if d.Unread {
			v.Set("show", "unread")
		}
		d.Older = "/notifications?" + v.Encode()
	}
	return s.page(c, "notifications", "account", "Notifications", d)
}

// openNotification marks a notification read and follows its link.
func (s *Server) openNotification(c *reqCtx) error {
	nid, err := pathUUID(c, id.Notification, "notification")
	if err != nil {
		// Emails sent before notifications had prefixed IDs link the bare UUID.
		if nid, err = uuid.Parse(c.r.PathValue("id")); err != nil {
			return apperr.NotFound("notification")
		}
	}
	n, err := s.svc.OpenNotification(c.ctx(), c.user.ID, nid)
	if err != nil {
		return err
	}
	// An org's notification is about its live data (core.notifyOrg sends
	// none in test mode), so its link opens in that org, live. A person
	// no longer in the org just follows the link.
	if n.OrgID != nil && (c.member == nil || c.member.OrgID != *n.OrgID || !c.session.Livemode) {
		if err := s.svc.SwitchContext(c.ctx(), c.session, *n.OrgID, true); err != nil && apperr.As(err).Kind != apperr.KindNotFound {
			return err
		}
	}
	to := "/notifications"
	if n.Link != "" {
		to = safeNext(n.Link)
	}
	http.Redirect(c.w, c.r, to, http.StatusSeeOther) //nolint:gosec // G710: the link went through safeNext
	return nil
}

func (s *Server) readAllNotifications(c *reqCtx) error {
	if err := s.svc.ReadAllNotifications(c.ctx(), core.AccountActor(c.user.ID, api.RequestID(c.ctx()))); err != nil {
		return err
	}
	return redirect(c, "/notifications", "All marked read.")
}

func (s *Server) notificationSettings(c *reqCtx) error {
	choices, err := s.svc.NotificationChoices(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	var account []core.NotificationType
	for _, t := range core.NotificationTypes {
		if t.Account {
			account = append(account, t)
		}
	}
	email, err := s.svc.NotificationEmailSetting(c.ctx(), c.user.ID)
	if err != nil {
		return err
	}
	return s.page(c, "notification_settings", "account", "Notification settings", struct {
		Choices []core.NotificationChoice
		Account []core.NotificationType
		Email   core.EmailSetting
	}{choices, account, email})
}

// saveEmailSetting records whether the person's notification email comes
// as things happen or in a daily summary.
func (s *Server) saveEmailSetting(c *reqCtx) error {
	err := s.svc.SetNotificationEmailSetting(c.ctx(), c.user.ID, core.EmailSetting{Digest: c.r.PostFormValue("digest") == "1",
		Timezone: c.r.PostFormValue("timezone")})
	if err != nil {
		if ae := apperr.As(err); ae.Kind == apperr.KindInvalid {
			return redirect(c, "/notifications/settings", ae.Message)
		}
		return err
	}
	return redirect(c, "/notifications/settings", "Saved.")
}

// saveNotificationSettings records every type's boxes: a box left
// unticked is off.
func (s *Server) saveNotificationSettings(c *reqCtx) error {
	choices, err := s.svc.NotificationChoices(c.ctx(), c.actor)
	if err != nil {
		return err
	}
	var changed []model.NotificationPref
	for _, ch := range choices {
		inApp, email := c.r.PostFormValue("in_app:"+ch.Key) == "1", c.r.PostFormValue("email:"+ch.Key) == "1"
		if inApp != ch.InApp || email != ch.Email {
			changed = append(changed, model.NotificationPref{Type: ch.Key, InApp: inApp, Email: email})
		}
	}
	if err := s.svc.SetNotificationChoices(c.ctx(), c.actor, changed); err != nil {
		return err
	}
	return redirect(c, "/notifications/settings", "Saved.")
}
