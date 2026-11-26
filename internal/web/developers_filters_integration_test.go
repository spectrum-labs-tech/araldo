// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/spectrum-labs-tech/araldo/internal/id"
	"github.com/spectrum-labs-tech/araldo/internal/model"
	"github.com/spectrum-labs-tech/araldo/internal/store"
)

// The events page finds the events about one record, and the request log
// finds a request by its ID or the start of its path; both keep their
// filters on the link to older rows.
func TestEventsAndRequestsSearch(t *testing.T) {
	t.Parallel()
	d := newDash(t)
	ctx := t.Context()
	get := func(path string) string {
		t.Helper()
		rec := d.send(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}

	evs, _, err := d.s.Events(ctx, d.owner, "", store.Page{Limit: 50})
	if err != nil || len(evs) == 0 {
		t.Fatalf("events: %d, %v", len(evs), err)
	}
	brand := id.Format(id.Brand, d.brand.ID)
	if got := get("/events?object=" + brand); !strings.Contains(got, "<code>channel.connected</code>") {
		t.Errorf("events about the brand show none:\n%s", got)
	}
	if got := get("/events?object=post_00000000000000000000000000"); !strings.Contains(got, "No events match.") {
		t.Errorf("events about nothing:\n%s", got)
	}

	now := time.Now().UTC()
	reqID := "req_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var rows []model.APIRequest
	for i, path := range []string{"/v1/posts", "/v1/newsletters", "/v1/posts/post_x/cancel"} {
		r := model.APIRequest{ID: id.New(), OrgID: d.owner.OrgID, Livemode: d.owner.Livemode, Method: http.MethodGet, Route: "GET " + path,
			Path: path, Status: 200, RequestID: "req_other" + string(rune('a'+i)), CreatedAt: now}
		if i == 1 {
			r.RequestID = reqID
		}
		rows = append(rows, r)
	}
	if err := d.st.InsertAPIRequests(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query      string
		has, lacks []string
	}{
		{"q=" + reqID, []string{"GET /v1/newsletters"}, []string{"GET /v1/posts<"}},
		{"q=/v1/posts", []string{"GET /v1/posts<", "GET /v1/posts/post_x/cancel"}, []string{"GET /v1/newsletters"}},
		{"q=/v1/po%25", []string{"No requests in the last 14 days match."}, []string{"GET /v1/posts<"}},
	} {
		got := get("/logs?" + tt.query)
		for _, w := range tt.has {
			if !strings.Contains(got, w) {
				t.Errorf("%q lacks %q", tt.query, w)
			}
		}
		for _, w := range tt.lacks {
			if strings.Contains(got, w) {
				t.Errorf("%q shows %q", tt.query, w)
			}
		}
	}
}
