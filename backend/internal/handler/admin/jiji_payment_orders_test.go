package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newJijiAdminPaymentTestClient(t *testing.T) *dbent.Client {
	t.Helper()

	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

type jijiAdminOrdersEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Items        []AdminPaymentOrderResult `json:"items"`
		Total        int64                     `json:"total"`
		Page         int                       `json:"page"`
		PageSize     int                       `json:"page_size"`
		Pages        int                       `json:"pages"`
		SortBy       string                    `json:"sort_by"`
		SortOrder    string                    `json:"sort_order"`
		UpdatedAfter string                    `json:"updated_after"`
	} `json:"data"`
}

func TestJijiAdminListOrders_IncrementalParamsAndResponseEcho(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ctx := context.Background()
	client := newJijiAdminPaymentTestClient(t)

	user, err := client.User.Create().
		SetEmail("admin-orders@example.com").
		SetPasswordHash("hash").
		SetUsername("admin-orders-user").
		Save(ctx)
	require.NoError(t, err)

	base := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	createOrder := func(seq int, createdAt, updatedAt time.Time) *dbent.PaymentOrder {
		t.Helper()
		o, createErr := client.PaymentOrder.Create().
			SetUserID(user.ID).
			SetUserEmail(user.Email).
			SetUserName(user.Username).
			SetAmount(20).
			SetPayAmount(20).
			SetFeeRate(0).
			SetRechargeCode(fmt.Sprintf("ADMIN-CODE-%d", seq)).
			SetOutTradeNo(fmt.Sprintf("sub2_jiji_admin_%d", seq)).
			SetPaymentType(payment.TypeAlipay).
			SetPaymentTradeNo(fmt.Sprintf("admin-trade-%d", seq)).
			SetOrderType(payment.OrderTypeBalance).
			SetStatus(service.OrderStatusCompleted).
			SetExpiresAt(base.Add(time.Hour)).
			SetClientIP("127.0.0.1").
			SetSrcHost("api.example.com").
			SetCreatedAt(createdAt).
			SetUpdatedAt(updatedAt).
			Save(ctx)
		require.NoError(t, createErr)
		return o
	}

	oldRefunded := createOrder(1, base.Add(-72*time.Hour), base.Add(10*time.Minute))
	boundary := createOrder(2, base.Add(-24*time.Hour), base.Add(123*time.Millisecond))
	beforeWindow := createOrder(3, base.Add(-1*time.Hour), base.Add(-time.Second))

	paymentSvc := service.NewPaymentService(client, nil, nil, nil, nil, nil, nil, nil, nil)
	handler := NewPaymentHandler(paymentSvc, nil)

	router := gin.New()
	router.GET("/api/v1/admin/payment/orders", handler.ListOrders)

	doGet := func(url string) (*httptest.ResponseRecorder, jijiAdminOrdersEnvelope) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var env jijiAdminOrdersEnvelope
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), "body=%s", rec.Body.String())
		return rec, env
	}

	t.Run("default request echoes created_at desc and omits updated_after", func(t *testing.T) {
		rec, env := doGet("/api/v1/admin/payment/orders?page=1&page_size=100")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 0, env.Code)
		require.Equal(t, "created_at", env.Data.SortBy)
		require.Equal(t, "desc", env.Data.SortOrder)
		require.Empty(t, env.Data.UpdatedAfter)
		require.NotContains(t, rec.Body.String(), `"updated_after"`)
		require.Equal(t, int64(3), env.Data.Total)
		require.Equal(t, []int64{beforeWindow.ID, boundary.ID, oldRefunded.ID}, extractAdminOrderIDs(env.Data.Items))
	})

	t.Run("incremental request filters by updated_after and echoes effective fields", func(t *testing.T) {
		rec, env := doGet("/api/v1/admin/payment/orders?page=1&page_size=100&sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00Z")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "updated_at", env.Data.SortBy)
		require.Equal(t, "desc", env.Data.SortOrder)
		require.Equal(t, "2026-12-27T04:00:00Z", env.Data.UpdatedAfter)
		require.Equal(t, int64(2), env.Data.Total)
		require.Equal(t, []int64{oldRefunded.ID, boundary.ID}, extractAdminOrderIDs(env.Data.Items))
	})

	t.Run("updated_after preserves sub-second precision and normalizes timezone to UTC", func(t *testing.T) {
		// 12:00:00.123+08:00 == 04:00:00.123Z (exact match on boundary)
		rec, env := doGet("/api/v1/admin/payment/orders?sort_by=UPDATED_AT&sort_order=DESC&updated_after=2026-12-27T12:00:00.123%2B08:00")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "updated_at", env.Data.SortBy)
		require.Equal(t, "desc", env.Data.SortOrder)
		require.Equal(t, "2026-12-27T04:00:00.123Z", env.Data.UpdatedAfter)
		require.Equal(t, int64(2), env.Data.Total)
		require.Equal(t, []int64{oldRefunded.ID, boundary.ID}, extractAdminOrderIDs(env.Data.Items))
	})

	t.Run("sub-microsecond updated_after excludes earlier microsecond row while echoing original UTC", func(t *testing.T) {
		rec, env := doGet("/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00.123000001Z")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "2026-12-27T04:00:00.123000001Z", env.Data.UpdatedAfter)
		require.Equal(t, int64(1), env.Data.Total)
		require.Equal(t, []int64{oldRefunded.ID}, extractAdminOrderIDs(env.Data.Items))
	})

	t.Run("valid boundary timezone offset +23:59 is accepted", func(t *testing.T) {
		rec, env := doGet("/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-28T03:59:00%2B23:59")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "2026-12-27T04:00:00Z", env.Data.UpdatedAfter)
		require.Equal(t, int64(2), env.Data.Total)
	})

	t.Run("invalid sort params fall back to defaults and echo effective values", func(t *testing.T) {
		rec, env := doGet("/api/v1/admin/payment/orders?sort_by=amount&sort_order=random")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "created_at", env.Data.SortBy)
		require.Equal(t, "desc", env.Data.SortOrder)
		require.Empty(t, env.Data.UpdatedAfter)
	})

	invalidUpdatedAfterCases := []struct {
		name string
		url  string
	}{
		{"non-RFC3339 date only", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27"},
		{"explicit empty updated_after", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after="},
		{"whitespace updated_after", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=%20%20"},
		{"malformed percent encoding", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=%ZZ"},
		{"duplicate updated_after", "/api/v1/admin/payment/orders?updated_after=2026-12-27T04:00:00Z&updated_after=2026-12-27T05:00:00Z"},
		{"timezone offset +24:00 out of range", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00%2B24:00"},
		{"timezone offset -24:00 out of range", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00-24:00"},
		{"timezone offset minute 60 out of range", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00%2B08:60"},
		{"single-digit hour rejected", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T4:00:00Z"},
		{"comma fractional separator rejected", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00,123Z"},
		{"trailing dot without digits rejected", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00.Z"},
		{"more than 9 fractional digits rejected", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00.1234560001Z"},
		{"impossible calendar date rejected", "/api/v1/admin/payment/orders?sort_by=updated_at&sort_order=desc&updated_after=2026-02-30T04:00:00Z"},
	}

	for _, tc := range invalidUpdatedAfterCases {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			rec, env := doGet(tc.url)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, http.StatusBadRequest, env.Code)
		})
	}
}

func TestJijiAdminListOrders_PageSizeClampingMatchesQueryLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ctx := context.Background()
	client := newJijiAdminPaymentTestClient(t)

	user, err := client.User.Create().
		SetEmail("admin-pagesize@example.com").
		SetPasswordHash("hash").
		SetUsername("admin-pagesize-user").
		Save(ctx)
	require.NoError(t, err)

	base := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	const totalOrders = 105
	for i := 1; i <= totalOrders; i++ {
		_, createErr := client.PaymentOrder.Create().
			SetUserID(user.ID).
			SetUserEmail(user.Email).
			SetUserName(user.Username).
			SetAmount(10).
			SetPayAmount(10).
			SetFeeRate(0).
			SetRechargeCode(fmt.Sprintf("PS-CODE-%d", i)).
			SetOutTradeNo(fmt.Sprintf("sub2_jiji_ps_%d", i)).
			SetPaymentType(payment.TypeAlipay).
			SetPaymentTradeNo(fmt.Sprintf("ps-trade-%d", i)).
			SetOrderType(payment.OrderTypeBalance).
			SetStatus(service.OrderStatusCompleted).
			SetExpiresAt(base.Add(time.Hour)).
			SetClientIP("127.0.0.1").
			SetSrcHost("api.example.com").
			SetCreatedAt(base.Add(time.Duration(i) * time.Second)).
			SetUpdatedAt(base.Add(time.Duration(i) * time.Second)).
			Save(ctx)
		require.NoError(t, createErr)
	}

	paymentSvc := service.NewPaymentService(client, nil, nil, nil, nil, nil, nil, nil, nil)
	handler := NewPaymentHandler(paymentSvc, nil)

	router := gin.New()
	router.GET("/api/v1/admin/payment/orders", handler.ListOrders)

	doGet := func(url string) jijiAdminOrdersEnvelope {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var env jijiAdminOrdersEnvelope
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		return env
	}

	p1 := doGet("/api/v1/admin/payment/orders?page=1&page_size=200&sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00Z")
	require.Equal(t, int64(totalOrders), p1.Data.Total)
	require.Equal(t, 100, p1.Data.PageSize)
	require.Equal(t, 2, p1.Data.Pages)
	require.Len(t, p1.Data.Items, 100)

	p2 := doGet("/api/v1/admin/payment/orders?page=2&page_size=200&sort_by=updated_at&sort_order=desc&updated_after=2026-12-27T04:00:00Z")
	require.Equal(t, int64(totalOrders), p2.Data.Total)
	require.Equal(t, 100, p2.Data.PageSize)
	require.Equal(t, 2, p2.Data.Pages)
	require.Len(t, p2.Data.Items, 5)

	seen := make(map[int64]struct{}, totalOrders)
	for _, item := range append(p1.Data.Items, p2.Data.Items...) {
		seen[item.ID] = struct{}{}
	}
	require.Len(t, seen, totalOrders)

	// limit alias should clamp identically
	limitResp := doGet("/api/v1/admin/payment/orders?page=1&limit=200&sort_by=updated_at&sort_order=desc")
	require.Equal(t, 100, limitResp.Data.PageSize)
	require.Equal(t, 2, limitResp.Data.Pages)
	require.Len(t, limitResp.Data.Items, 100)
}

func extractAdminOrderIDs(items []AdminPaymentOrderResult) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
