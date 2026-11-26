// SPDX-License-Identifier: AGPL-3.0-or-later

package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/apperr"
	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/keyring"
	"github.com/spectrum-labs-tech/araldo/internal/media"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/platform"
	"github.com/spectrum-labs-tech/araldo/internal/store"
)

// Media (ADR 0017).
const (
	// MaxPostMedia is the most media one post can carry (the most any
	// platform takes).
	MaxPostMedia = 10
	// UnusedMediaTTL is how long media no post uses is kept.
	UnusedMediaTTL    = 24 * time.Hour
	mediaFetchTimeout = 30 * time.Second
	maxFilename       = 200
)

// Blobs stores media files outside Postgres (ADR 0017); *blob.S3 is one.
type Blobs interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// mediaClient fetches media by URL: refusing private addresses unless
// allowed, and following up to five redirects, each checked again.
func mediaClient(base *http.Client) *http.Client {
	c := *base
	// Each fetch bounds itself with its context: an image briefly, a video
	// for as long as it takes to arrive.
	c.Timeout = 0
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return fmt.Errorf("redirect to %s", req.URL.Scheme)
		}
		return nil
	}
	return &c
}

// MediaInput creates media from a file.
type MediaInput struct {
	BrandID  uuid.UUID
	Data     []byte
	Filename string
	Alt      string
	// Keep keeps it in the library until deleted; otherwise it is pruned
	// once no post, issue or email theme has used it for a day.
	Keep bool
}

// CreateMedia stores an image for posts to use (ADR 0017).
func (s *Service) CreateMedia(ctx context.Context, a Actor, in MediaInput) (*model.Media, error) {
	if err := a.require(PermPostsWrite); err != nil {
		return nil, err
	}
	b, err := s.Brand(ctx, a, in.BrandID)
	if err != nil {
		return nil, err
	}
	var ps apperr.Problems
	switch {
	case len(in.Data) == 0:
		ps.Add("media_empty", "file", "The file is empty.")
	case len(in.Data) > media.MaxBytes:
		ps.Add("media_too_large", "file", "Images are limited to %d MiB.", media.MaxBytes>>20)
	}
	alt := strings.TrimSpace(in.Alt)
	if utf8.RuneCountInString(alt) > media.MaxAlt {
		ps.Add("alt_too_long", "alt", "Alt text is limited to %d characters.", media.MaxAlt)
	}
	if err := ps.Err("The file cannot be used."); err != nil {
		return nil, err
	}
	info, err := media.Inspect(in.Data)
	if err != nil {
		reason := err.Error()
		if errors.Is(err, media.ErrUnsupported) {
			reason = "this is " + strings.SplitN(http.DetectContentType(in.Data), ";", 2)[0]
		}
		return nil, apperr.Invalid("media_type_unsupported", "file", "Send a JPEG, PNG, GIF or WebP image; %s.", reason)
	}
	sum := sha256.Sum256(in.Data)
	m := &model.Media{ID: id.New(), OrgID: a.OrgID, BrandID: b.ID, Livemode: a.Livemode, ContentType: info.Type, Size: int64(len(in.Data)),
		Width: info.Width, Height: info.Height, Transparent: info.Transparent, SHA256: sum[:], Alt: alt, Filename: cleanFilename(in.Filename),
		Storage: model.StoragePostgres, CreatedByUser: a.UserID, CreatedByKey: a.KeyID, Kept: in.Keep}
	if s.blobs != nil {
		m.Storage = model.StorageS3
		m.StorageKey = id.Format(id.Org, a.OrgID) + "/" + id.Format(id.Media, m.ID) + media.Extension(info.Type)
		if err := s.blobs.Put(ctx, m.StorageKey, in.Data, info.Type); err != nil {
			return nil, fmt.Errorf("storing media: %w", err)
		}
	}
	err = s.store.InTx(ctx, func(tx *store.Store) error {
		if err := tx.CreateMedia(ctx, m, in.Data); err != nil {
			return err
		}
		return s.audit(ctx, tx, a, "media.create", id.Format(id.Media, m.ID), map[string]any{"bytes": m.Size, "type": m.ContentType})
	})
	if err != nil {
		s.deleteBlob(ctx, m)
		return nil, err
	}
	stored, err := s.store.Media(ctx, a.OrgID, m.ID)
	return stored, err
}

// ImportMedia fetches an image or a video from a public URL and stores
// it, kept in the library when keep is set. A video streams into storage
// (ADR 0027).
func (s *Service) ImportMedia(ctx context.Context, a Actor, brandID uuid.UUID, rawURL, alt string, keep bool) (*model.Media, error) {
	if err := a.require(PermPostsWrite); err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, apperr.Invalid("url_invalid", "url", "Give an http or https URL.")
	}
	fail := func(format string, args ...any) error {
		return apperr.Invalid("url_unreachable", "url", "Could not fetch the file: "+format, args...)
	}
	// An image, and every answer's headers, must come quickly; once the
	// body is known to be a video, it may take longer.
	ctx, cancel := context.WithTimeout(ctx, videoFetchTimeout)
	defer cancel()
	quick := time.AfterFunc(mediaFetchTimeout, cancel)
	defer quick.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fail("%v.", err)
	}
	req.Header.Set("User-Agent", "Araldo (+https://github.com/spectrum-labs-tech/araldo)")
	req.Header.Set("Accept", strings.Join(append(append([]string{}, media.Types...), media.VideoTypes...), ", "))
	resp, err := s.MediaHTTP.Do(req) //nolint:gosec // G704: the client refuses private addresses unless the operator allows them
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is already in the message's context
		}
		return nil, fail("%v.", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fail("the server answered HTTP %d.", resp.StatusCode)
	}
	br := bufio.NewReader(resp.Body)
	if head, _ := br.Peek(12); IsVideoStart(head) {
		quick.Stop()
		st, err := s.StageVideo(ctx, a, br, path.Base(u.Path))
		if err != nil {
			return nil, err
		}
		m, err := s.CreateVideo(ctx, a, st, brandID, alt, keep)
		if err != nil {
			s.DiscardVideo(ctx, st)
		}
		return m, err
	}
	data, err := io.ReadAll(io.LimitReader(br, media.MaxBytes+1))
	if err != nil {
		return nil, fail("%v.", err)
	}
	if len(data) > media.MaxBytes {
		return nil, apperr.Invalid("media_too_large", "url", "Images are limited to %d MiB.", media.MaxBytes>>20)
	}
	return s.CreateMedia(ctx, a, MediaInput{BrandID: brandID, Data: data, Filename: path.Base(u.Path), Alt: alt, Keep: keep})
}

// MaxVideoBytes is the largest video this install accepts, or 0 when it
// cannot store video.
func (s *Service) MaxVideoBytes() int64 {
	if _, err := s.videoBlobs(); err != nil {
		return 0
	}
	return s.maxVideoBytes()
}

// cleanFilename keeps the last path element of a client's file name, for
// display only.
func cleanFilename(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "." || name == ".." {
		return ""
	}
	if utf8.RuneCountInString(name) > maxFilename {
		name = string([]rune(name)[:maxFilename])
	}
	return name
}

// Media returns one of the actor's media items.
func (s *Service) Media(ctx context.Context, a Actor, mediaID uuid.UUID) (*model.Media, error) {
	if err := a.requireAny(PermPostsRead, PermPostsWrite); err != nil {
		return nil, err
	}
	return s.visibleMedia(ctx, a, mediaID)
}

func (s *Service) visibleMedia(ctx context.Context, a Actor, mediaID uuid.UUID) (*model.Media, error) {
	m, err := s.store.Media(ctx, a.OrgID, mediaID)
	if err != nil {
		return nil, notFound(err, "media")
	}
	if m.Livemode != a.Livemode || a.brandAllowed(m.BrandID) != nil {
		return nil, apperr.NotFound("media")
	}
	return m, nil
}

// MediaFilter narrows a listing.
type MediaFilter = store.MediaFilter

// MediaList lists media newest first.
func (s *Service) MediaList(ctx context.Context, a Actor, f MediaFilter, page store.Page) ([]*model.Media, bool, error) {
	if err := a.requireAny(PermPostsRead, PermPostsWrite); err != nil {
		return nil, false, err
	}
	if a.BrandID != nil {
		f.BrandID = a.BrandID
	}
	if len(f.Query) > 200 {
		return nil, false, apperr.Invalid("query_too_long", "q", "Search for at most 200 characters.")
	}
	if f.Kind != "" && f.Kind != "image" && f.Kind != "video" {
		return nil, false, apperr.Invalid("kind_invalid", "kind", "Kind is image or video.")
	}
	return s.store.MediaList(ctx, a.OrgID, a.Livemode, f, page)
}

// MediaUpdate changes what can change about media: its alt text, and
// whether the library keeps it. Nil leaves a field as it is.
type MediaUpdate struct {
	Alt  *string
	Kept *bool
}

// UpdateMedia changes a media item's alt text or whether it is kept; the
// file never changes.
func (s *Service) UpdateMedia(ctx context.Context, a Actor, mediaID uuid.UUID, in MediaUpdate) (*model.Media, error) {
	if err := a.require(PermPostsWrite); err != nil {
		return nil, err
	}
	var alt string
	if in.Alt != nil {
		alt = strings.TrimSpace(*in.Alt)
		if utf8.RuneCountInString(alt) > media.MaxAlt {
			return nil, apperr.Invalid("alt_too_long", "alt", "Alt text is limited to %d characters.", media.MaxAlt)
		}
	}
	m, err := s.visibleMedia(ctx, a, mediaID)
	if err != nil {
		return nil, err
	}
	err = s.store.InTx(ctx, func(tx *store.Store) error {
		if in.Alt != nil {
			if err := tx.SetMediaAlt(ctx, a.OrgID, m.ID, alt); err != nil {
				return err
			}
		}
		if in.Kept != nil {
			if err := tx.SetMediaKept(ctx, a.OrgID, m.ID, *in.Kept); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, a, "media.update", id.Format(id.Media, m.ID), nil)
	})
	if err != nil {
		return nil, err
	}
	if in.Alt != nil {
		m.Alt = alt
	}
	if in.Kept != nil {
		m.Kept = *in.Kept
	}
	return m, nil
}

// MediaUses counts what uses media.
type MediaUses = store.MediaUses

// MediaUsage counts the posts, issues and email themes that use one of the
// actor's media items, which keep it from being deleted.
func (s *Service) MediaUsage(ctx context.Context, a Actor, mediaID uuid.UUID) (MediaUses, error) {
	m, err := s.Media(ctx, a, mediaID)
	if err != nil {
		return MediaUses{}, err
	}
	return s.store.MediaUsage(ctx, a.OrgID, m.ID)
}

// DeleteMedia deletes media no post uses.
func (s *Service) DeleteMedia(ctx context.Context, a Actor, mediaID uuid.UUID) error {
	if err := a.require(PermPostsWrite); err != nil {
		return err
	}
	m, err := s.visibleMedia(ctx, a, mediaID)
	if err != nil {
		return err
	}
	err = s.store.InTx(ctx, func(tx *store.Store) error {
		if err := tx.DeleteMedia(ctx, a.OrgID, m.ID); err != nil {
			return err
		}
		return s.audit(ctx, tx, a, "media.delete", id.Format(id.Media, m.ID), nil)
	})
	if errors.Is(err, store.ErrReferenced) {
		return apperr.Conflict("media_in_use", "A post, newsletter issue or email theme uses this media, so it is kept as long as they do.")
	}
	if err != nil {
		return notFound(err, "media")
	}
	s.deleteBlob(ctx, m)
	return nil
}

// MediaContent opens a media item's file, for the dashboard to show.
func (s *Service) MediaContent(ctx context.Context, a Actor, mediaID uuid.UUID) (*model.Media, io.ReadCloser, error) {
	m, err := s.Media(ctx, a, mediaID)
	if err != nil {
		return nil, nil, err
	}
	rc, err := s.openMedia(ctx, m)
	return m, rc, err
}

// seekableFile is a file held in memory, which can be served in ranges.
type seekableFile struct{ *bytes.Reader }

func (seekableFile) Close() error { return nil }

// openMedia opens the file wherever it is stored. One in memory (from
// Postgres, or resized) is also an io.Seeker.
func (s *Service) openMedia(ctx context.Context, m *model.Media) (io.ReadCloser, error) {
	switch m.Storage {
	case model.StoragePostgres:
		data, err := s.store.MediaBlob(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		return seekableFile{bytes.NewReader(data)}, nil
	case model.StorageS3:
		if s.blobs == nil {
			return nil, fmt.Errorf("media %s is in S3, which is not configured", id.Format(id.Media, m.ID))
		}
		return s.blobs.Get(ctx, m.StorageKey)
	}
	return nil, fmt.Errorf("media %s: unknown storage %q", id.Format(id.Media, m.ID), m.Storage)
}

// deleteBlob removes a file stored outside Postgres; a failure leaves an
// orphan file, which is logged rather than undoing the delete.
func (s *Service) deleteBlob(ctx context.Context, m *model.Media) {
	if m.Storage != model.StorageS3 || s.blobs == nil {
		return
	}
	if err := s.blobs.Delete(context.WithoutCancel(ctx), m.StorageKey); err != nil {
		s.log.WarnContext(ctx, "deleting a media file failed", "media", id.Format(id.Media, m.ID), "err", err)
	}
}

// PruneUnusedMedia deletes media that no post has used for a day.
func (s *Service) PruneUnusedMedia(ctx context.Context) (int, error) {
	return s.pruneUnusedMedia(ctx, nil)
}

// pruneUnusedMedia prunes one org's media, or (orgID nil) every org's.
func (s *Service) pruneUnusedMedia(ctx context.Context, orgID *uuid.UUID) (int, error) {
	unused, err := s.store.UnusedMedia(ctx, orgID, s.Now().Add(-UnusedMediaTTL), 100)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range unused {
		err := s.store.DeleteMedia(ctx, m.OrgID, m.ID)
		if errors.Is(err, store.ErrReferenced) || errors.Is(err, store.ErrNotFound) {
			continue // a post took it, or someone deleted it, meanwhile
		}
		if err != nil {
			return n, err
		}
		s.deleteBlob(ctx, m)
		n++
	}
	return n, nil
}

// postMedia resolves a post's media IDs: each must exist in the actor's
// mode and belong to the post's brand.
func (s *Service) postMedia(ctx context.Context, a Actor, brandID uuid.UUID, ids []uuid.UUID, ps *apperr.Problems) []*model.Media {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > MaxPostMedia {
		ps.Add("too_much_media", "media", "A post carries at most %d media items.", MaxPostMedia)
		return nil
	}
	found, err := s.store.MediaByIDs(ctx, a.OrgID, ids)
	if err != nil {
		ps.Add("media_missing", "media", "Could not read the media.")
		return nil
	}
	byID := map[uuid.UUID]*model.Media{}
	for _, m := range found {
		byID[m.ID] = m
	}
	out := make([]*model.Media, 0, len(ids))
	seen := map[uuid.UUID]bool{}
	for i, mid := range ids {
		param := fmt.Sprintf("media[%d]", i)
		m := byID[mid]
		switch {
		case seen[mid]:
			ps.Add("media_duplicate", param, "Media %s is listed twice.", id.Format(id.Media, mid))
		case m == nil || m.Livemode != a.Livemode:
			ps.Add("media_missing", param, "No such media %s in this mode.", id.Format(id.Media, mid))
		case m.BrandID != brandID:
			ps.Add("media_other_brand", param, "Media %s belongs to another brand.", id.Format(id.Media, mid))
		default:
			out = append(out, m)
		}
		seen[mid] = true
	}
	return out
}

// ruleMedia describes media for rule checks.
func ruleMedia(ms []*model.Media) []platform.Media {
	out := make([]platform.Media, 0, len(ms))
	for _, m := range ms {
		out = append(out, platform.Media{Type: m.ContentType, Size: m.Size, Width: m.Width, Height: m.Height, Alt: m.Alt, Transparent: m.Transparent,
			Duration: time.Duration(m.DurationMS) * time.Millisecond, FrameRate: m.FrameRate, VideoCodec: m.VideoCodec, AudioCodec: m.AudioCodec})
	}
	return out
}

// payloadMedia describes media for an adapter, opening each file when it
// is read. An image that does not fit the platform's rules is resized for
// it now, and its link serves the resized copy (ADR 0027).
func (s *Service) payloadMedia(ctx context.Context, ms []*model.Media, rules platform.Rules) ([]platform.Media, error) {
	out := ruleMedia(ms)
	for i, m := range ms {
		rs, needed, possible := rules.ResizeFor(out[i])
		if !needed || !possible {
			out[i].Open = func(ctx context.Context) (io.ReadCloser, error) { return s.openMedia(ctx, m) }
			out[i].URL = s.MediaLink(ctx, m)
			continue
		}
		data, info, err := s.fitMedia(ctx, m, rs)
		if err != nil {
			return nil, err
		}
		fitted := platform.Media{Type: info.Type, Width: info.Width, Height: info.Height, Alt: m.Alt}.WithData(data)
		fitted.URL = s.mediaLinkFor(ctx, m, rules.Provider)
		out[i] = fitted
	}
	return out, nil
}

// fitMedia resizes an image as rs says. A failure to read the file may be
// passing; an image that cannot be made to fit never will.
func (s *Service) fitMedia(ctx context.Context, m *model.Media, rs platform.Resize) ([]byte, media.Info, error) {
	rc, err := s.openMedia(ctx, m)
	if err != nil {
		return nil, media.Info{}, &platform.Error{Kind: platform.Transient, Code: "media_unreadable", Msg: "reading the image", Err: err}
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, m.Size+1))
	if err != nil {
		return nil, media.Info{}, &platform.Error{Kind: platform.Transient, Code: "media_unreadable", Msg: "reading the image", Err: err}
	}
	out, info, err := media.Fit(data, media.Info{Type: m.ContentType, Width: m.Width, Height: m.Height, Transparent: m.Transparent}, rs.MaxBytes, rs.MaxSum)
	if err != nil {
		return nil, media.Info{}, &platform.Error{Kind: platform.Rejected, Code: "media_unfit", Msg: rs.Why + ", and resizing failed: " + err.Error()}
	}
	return out, info, nil
}

// MediaLinkTTL is how long a signed media link works: long enough for a
// platform to fetch the file, short enough not to matter if it leaks.
const MediaLinkTTL = time.Hour

// MediaLink is a public link to m's file, signed and expiring (ADR 0021),
// for platforms that fetch images themselves. Without a signing key (no
// master keys, or their key service down) it is empty.
func (s *Service) MediaLink(ctx context.Context, m *model.Media) string {
	return s.expiringLink(ctx, m, "")
}

// expiringLink is a signed link to m's file that works for MediaLinkTTL:
// to the file itself, or with p, to its copy resized for p. Empty without
// master keys or a base URL.
func (s *Service) expiringLink(ctx context.Context, m *model.Media, p platform.Provider) string {
	key := s.linkKey(ctx)
	if key == nil || s.cfg.BaseURL == "" {
		return ""
	}
	exp := s.Now().Add(MediaLinkTTL).Unix()
	q := url.Values{"expires": {strconv.FormatInt(exp, 10)}}
	if p != "" {
		q.Set("for", string(p))
		q.Set("signature", mediaSignature(key, m.ID, exp, p))
	} else {
		q.Set("signature", mediaSignature(key, m.ID, exp))
	}
	return s.cfg.BaseURL + "/v1/media/" + id.Format(id.Media, m.ID) + "/content?" + q.Encode()
}

// linkKey is the key media links are signed with, or nil (logged) while it
// cannot be loaded.
func (s *Service) linkKey(ctx context.Context) []byte {
	key, err := s.signingKey(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "media links unavailable", "err", err)
		return nil
	}
	return key
}

func (s *Service) signingKey(ctx context.Context) ([]byte, error) {
	if s.keys == nil {
		return nil, keyring.ErrUnavailable
	}
	return s.keys.Derive(ctx, "media-links")
}

// mediaLinkFor is MediaLink for the copy of an image resized for a
// platform; the platform is signed with the rest.
func (s *Service) mediaLinkFor(ctx context.Context, m *model.Media, p platform.Provider) string {
	return s.expiringLink(ctx, m, p)
}

func mediaSignature(key []byte, mediaID uuid.UUID, expires int64, forProvider ...platform.Provider) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(mediaID.String() + "|" + strconv.FormatInt(expires, 10)))
	for _, p := range forProvider {
		mac.Write([]byte("|" + string(p)))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// EmailMediaLink is a public link to m's file that does not expire, for
// newsletters, which are read long after they are sent (ADR 0024). Its
// signature is bound to that purpose, so it cannot stand in for a
// platform's expiring link. Empty without master keys or a base URL.
func (s *Service) EmailMediaLink(ctx context.Context, m *model.Media) string {
	key := s.linkKey(ctx)
	if key == nil || s.cfg.BaseURL == "" {
		return ""
	}
	return s.cfg.BaseURL + "/v1/media/" + id.Format(id.Media, m.ID) + "/content?signature=" + emailMediaSignature(key, m.ID)
}

func emailMediaSignature(key []byte, mediaID uuid.UUID) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(mediaID.String() + "|email"))
	return hex.EncodeToString(mac.Sum(nil))
}

// LinkedMedia opens a file by a signed link: the signature must match and
// the link must not have expired, or, without an expiry, the signature must
// be a newsletter's. Any failure is "not found", saying nothing about which
// part was wrong, except that the signing key is unavailable, which is a
// 503 for the fetcher to retry.
//
// With forProvider, the link is to the copy resized for that platform.
func (s *Service) LinkedMedia(ctx context.Context, ref, expires, signature, forProvider string) (*model.Media, io.ReadCloser, error) {
	missing := apperr.NotFound("media")
	mid, err := id.Parse(id.Media, ref)
	if err != nil {
		return nil, nil, missing
	}
	key, err := s.signingKey(ctx)
	if err != nil {
		return nil, nil, err
	}
	var want string
	switch {
	case expires == "" && forProvider == "":
		want = emailMediaSignature(key, mid)
	case expires == "":
		return nil, nil, missing
	default:
		exp, err := strconv.ParseInt(expires, 10, 64)
		now := s.Now()
		if err != nil || now.Unix() > exp || time.Unix(exp, 0).After(now.Add(MediaLinkTTL+time.Minute)) {
			return nil, nil, missing
		}
		if forProvider != "" {
			want = mediaSignature(key, mid, exp, platform.Provider(forProvider))
		} else {
			want = mediaSignature(key, mid, exp)
		}
	}
	if !hmac.Equal([]byte(want), []byte(signature)) {
		return nil, nil, missing
	}
	m, err := s.store.MediaAnyOrg(ctx, mid)
	if err != nil {
		return nil, nil, notFound(err, "media")
	}
	if rules, ok := platform.RulesFor(platform.Provider(forProvider)); ok {
		pm := ruleMedia([]*model.Media{m})[0]
		if rs, needed, possible := rules.ResizeFor(pm); needed && possible {
			data, info, err := s.fitMedia(ctx, m, rs)
			if err != nil {
				return nil, nil, err
			}
			fitted := *m
			fitted.ContentType, fitted.Size, fitted.Width, fitted.Height = info.Type, int64(len(data)), info.Width, info.Height
			return &fitted, seekableFile{bytes.NewReader(data)}, nil
		}
	}
	rc, err := s.openMedia(ctx, m)
	return m, rc, err
}
