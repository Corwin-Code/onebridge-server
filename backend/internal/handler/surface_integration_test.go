//go:build integration

package handler

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type surfacePeople struct{ service.UserRepository }

func (surfacePeople) GetByID(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id}, nil
}

type surfaceMemberships struct {
	service.UserSubscriptionRepository
}

func (surfaceMemberships) ListActiveByUserID(context.Context, int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type surfaceNews struct{ service.AnnouncementRepository }

func (surfaceNews) ListActive(context.Context, time.Time) ([]service.Announcement, error) {
	return []service.Announcement{{ID: 1, Title: "OneBridge", Status: "active", CreatedAt: time.Now()}, {ID: 2, Status: "draft"}}, nil
}
func (s surfaceNews) GetByID(ctx context.Context, id int64) (*service.Announcement, error) {
	news, _ := s.ListActive(ctx, time.Now())
	if id != 1 {
		return nil, service.ErrAnnouncementNotFound
	}
	return &news[0], nil
}

type surfaceReads struct {
	service.AnnouncementReadRepository
	read map[int64]time.Time
}

func (r surfaceReads) GetReadMapByUser(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return r.read, nil
}
func (r surfaceReads) MarkRead(_ context.Context, id, _ int64, at time.Time) error {
	r.read[id] = at
	return nil
}
func (r surfaceReads) MarkVisibleRead(_ context.Context, _ int64, ids []int64, at time.Time) error {
	for _, id := range ids {
		r.read[id] = at
	}
	return nil
}

func TestSurfaceInboxAndProducts(t *testing.T) {
	f := newCatalogFixture(t)
	reads := surfaceReads{read: map[int64]time.Time{}}
	h := f.h.Notifications(NewAnnouncementHandler(service.NewAnnouncementService(surfaceNews{}, reads, surfacePeople{}, surfaceMemberships{})))
	const inbox = "/api/v1/client/notifications"
	const old = "?desktop_version=0.9.0"
	const meta = "/api/v1/public/desktop-version"
	f.api.GET(meta, f.h.DesktopVersion)
	f.api.GET("/unauthenticated", h)
	f.request("GET", "/unauthenticated", "", 401)
	version := f.request("GET", meta, "", 200)
	require.Equal(t, "https://onebridge.site/downloads", gjson.GetBytes(version.Body.Bytes(), "data.download_url").String())
	require.Equal(t, "no-cache", version.Header().Get("Cache-Control"))
	require.Equal(t, "1.0.0", gjson.GetBytes(version.Body.Bytes(), "data.latest_version").String())
	f.api.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Request.Header.Set("OneBridge-Contract", "0.1.0-draft.4")
	})
	f.api.GET(inbox, h)
	f.api.POST(inbox+"/:id/read", h)
	f.api.POST(inbox+"/read-all", h)
	f.api.DELETE(inbox, h)
	const profile = "/api/v1/client/profile"
	f.api.GET(profile, f.h.Profile)
	_, err := f.db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','issuer','merchant',1,true)`)
	require.NoError(t, err)
	page := f.request("GET", profile, "", 200)
	data := gjson.GetBytes(page.Body.Bytes(), "data")
	require.Equal(t, "0.1.0-draft.4", data.Get("contract_version").String())
	require.Equal(t, "2500", data.Get("topup_products.0.amount_cny_fen").String())
	require.Equal(t, "wechat_native", data.Get("topup_products.0.methods.0").String())
	require.Len(t, data.Get("topup_products").Array(), 6)
	f.request("GET", profile, "", 304, page.Header().Get("ETag"))
	// A top-up bonus the operator sets reaches the profile a buyer reads.
	const offers = "/api/admin/commerce/topup-offers"
	f.api.GET(offers, f.h.ListTopupOffers)
	f.api.PUT(offers, f.h.SaveTopupBonus)
	listed := gjson.GetBytes(f.request("GET", offers, "", 200).Body.Bytes(), "data")
	require.Equal(t, int64(5000), listed.Get("max_bonus_bps").Int())
	require.JSONEq(t, `["2500","5000","10000","20000","50000","100000"]`, listed.Get("offers.#.amount_cny_fen").Raw)
	require.Equal(t, "0", listed.Get("offers.2.bonus_units").String())
	const tenth = `{"offers":[{"amount_cny_fen":"10000","bonus_bps":1000,"expected_bonus_units":"0"}]}`
	f.request("PUT", offers, `{"offers":[{"amount_cny_fen":"10000","bonus_bps":1000,"expected_bonus_units":"0","grant_units":"1"}]}`, 400)
	saved := f.request("PUT", offers, tenth, 200)
	require.Contains(t, saved.Header().Get("Cache-Control"), "no-store")
	require.Equal(t, "1000000000", gjson.GetBytes(saved.Body.Bytes(), "data.offers.2.bonus_units").String())
	require.Equal(t, int64(5000), gjson.GetBytes(saved.Body.Bytes(), "data.max_bonus_bps").Int())
	stale := f.request("PUT", offers, tenth, 409)
	require.Equal(t, "bonus_changed", gjson.GetBytes(stale.Body.Bytes(), "reason").String())
	bought := gjson.GetBytes(f.request("GET", profile, "", 200, page.Header().Get("ETag")).Body.Bytes(), "data.topup_products")
	require.Equal(t, "11000000000", bought.Get("2.grant_units").String())
	require.Equal(t, "20000000000", bought.Get("3.grant_units").String())
	list := func(query string) gjson.Result {
		w := f.request("GET", inbox+query, "", 200)
		require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
		return gjson.GetBytes(w.Body.Bytes(), "data.items")
	}
	f.request("GET", inbox+"?desktop_version=bad", "", 400)
	require.Len(t, list("").Array(), 2)
	require.Len(t, list("?desktop_version="+desktopRelease).Array(), 2)
	require.Len(t, list("?desktop_version=1.1.0").Array(), 2)
	require.Len(t, list(old).Array(), 3)
	require.Equal(t, "desktop-1.0.0", list(old).Get(`#(category=="update").id`).String())
	f.request("POST", inbox+"/announcement-2/read", "", 404)
	f.request("POST", inbox+"/announcement-1/read", "", 204)
	require.Contains(t, reads.read, int64(1))
	f.request("POST", inbox+"/read-all"+old, "", 204)
	for _, item := range list(old).Array() {
		require.True(t, item.Get("read").Bool())
	}
	f.request("DELETE", inbox+old, "", 204)
	require.Empty(t, list(old).Array())
	// A model is news once it can be used: published, and listed for the
	// native path.
	f.publish()
	require.Empty(t, list(old).Array())
	f.serve("demo")
	notices := list(old).Array()
	require.Len(t, notices, 1)
	require.Equal(t, "model", notices[0].Get("category").String())
	require.Equal(t, "Demo", notices[0].Get("content").String())
	require.False(t, notices[0].Get("read").Bool())
}

// The sign-up gift the operator switches on is on the first page a new
// account loads, and not on the pages of an account from before.
func TestSurfaceSignupGift(t *testing.T) {
	f := newCatalogFixture(t)
	as := int64(1)
	f.api.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: as})
	})
	const gift = "/api/admin/commerce/signup-gift"
	f.api.GET(gift, f.h.ShowSignupGift)
	f.api.PUT(gift, f.h.SaveSignupGift)
	const summary = "/api/v1/client/billing/summary"
	f.api.GET(summary, f.h.GiveSignupGift, f.h.Summary)
	available := func(user int64) string {
		as = user
		return gjson.GetBytes(f.request("GET", summary, "", 200).Body.Bytes(), "data.available_units").String()
	}

	shown := gjson.GetBytes(f.request("GET", gift, "", 200).Body.Bytes(), "data")
	require.JSONEq(t, `{"enabled":false,"grant_units":"500000000","daily_budget_units":null,"since":null,
      "granted_today":{"accounts":0,"units":"0"},"granted_total":{"accounts":0,"units":"0"}}`, shown.Get("gift").Raw)
	require.Equal(t, "10000000000000", shown.Get("max_daily_budget_units").String())
	require.Equal(t, "0", available(2))

	const start = `{"enabled":true,"daily_budget_units":"5000000000","expected_enabled":false,"expected_daily_budget_units":null}`
	as = 1
	f.request("PUT", gift, `{"enabled":true,"daily_budget_units":null,"expected_enabled":false,"expected_daily_budget_units":null,"grant_units":"1"}`, 400)
	f.request("PUT", gift, `{"enabled":true,"daily_budget_units":"400000000","expected_enabled":false,"expected_daily_budget_units":null}`, 422)
	f.request("PUT", gift, `{"daily_budget_units":null,"expected_enabled":false,"expected_daily_budget_units":null}`, 422)
	saved := f.request("PUT", gift, start, 200)
	require.Contains(t, saved.Header().Get("Cache-Control"), "no-store")
	running := gjson.GetBytes(saved.Body.Bytes(), "data.gift")
	require.True(t, running.Get("enabled").Bool())
	require.Equal(t, "5000000000", running.Get("daily_budget_units").String())
	since, err := time.Parse(time.RFC3339Nano, running.Get("since").String())
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), since, time.Minute)
	stale := f.request("PUT", gift, start, 409)
	require.Equal(t, "signup_gift_changed", gjson.GetBytes(stale.Body.Bytes(), "reason").String())

	// Account 2 signs up now. Account 3 signed up the day before.
	_, err = f.db.Exec(`UPDATE users SET created_at=now() WHERE id=2; UPDATE users SET created_at=now()-interval '1 day' WHERE id=3`)
	require.NoError(t, err)
	require.Equal(t, "500000000", available(2))
	require.Equal(t, "500000000", available(2))
	require.Equal(t, "0", available(3))
	as = 1
	given := gjson.GetBytes(f.request("GET", gift, "", 200).Body.Bytes(), "data.gift")
	require.JSONEq(t, `{"accounts":1,"units":"500000000"}`, given.Get("granted_today").Raw)
	require.JSONEq(t, `{"accounts":1,"units":"500000000"}`, given.Get("granted_total").Raw)
}
