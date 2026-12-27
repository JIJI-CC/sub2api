package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestNormalizeJijiPaymentOrderPageSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input int
		want  int
	}{
		{-10, defaultPageSize},
		{0, defaultPageSize},
		{1, 1},
		{50, 50},
		{100, maxPageSize},
		{200, maxPageSize},
		{1000, maxPageSize},
	}

	for _, tt := range tests {
		require.Equal(t, tt.want, NormalizeJijiPaymentOrderPageSize(tt.input), "input=%d", tt.input)
	}
}

func TestCeilJijiTimeToMicrosecond(t *testing.T) {
	t.Parallel()

	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	base := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		input time.Time
		want  time.Time
	}{
		{"whole second unchanged", base, base},
		{"exact microsecond unchanged", base.Add(123456 * time.Microsecond), base.Add(123456 * time.Microsecond)},
		{"1ns above microsecond ceils up", base.Add(123456*time.Microsecond + time.Nanosecond), base.Add(123457 * time.Microsecond)},
		{"999ns above microsecond ceils up", base.Add(123456*time.Microsecond + 999*time.Nanosecond), base.Add(123457 * time.Microsecond)},
		{"non-UTC timezone converts to UTC and ceils", base.Add(time.Nanosecond).In(shanghai), base.Add(time.Microsecond)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ceilJijiTimeToMicrosecond(tt.input)
			require.Equal(t, time.UTC, got.Location())
			require.True(t, got.Equal(tt.want), "got=%s want=%s", got.Format(time.RFC3339Nano), tt.want.Format(time.RFC3339Nano))
		})
	}
}

func TestNormalizeJijiPaymentOrderSort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		sortBy    string
		sortOrder string
		wantBy    string
		wantOrder string
	}{
		{"empty defaults", "", "", JijiPaymentOrderSortByCreatedAt, JijiPaymentOrderSortOrderDesc},
		{"created_at desc", "created_at", "desc", JijiPaymentOrderSortByCreatedAt, JijiPaymentOrderSortOrderDesc},
		{"created_at asc", "created_at", "asc", JijiPaymentOrderSortByCreatedAt, JijiPaymentOrderSortOrderAsc},
		{"updated_at desc", "updated_at", "desc", JijiPaymentOrderSortByUpdatedAt, JijiPaymentOrderSortOrderDesc},
		{"updated_at asc uppercase whitespace", "  UPDATED_AT ", " ASC ", JijiPaymentOrderSortByUpdatedAt, JijiPaymentOrderSortOrderAsc},
		{"unknown values fallback", "amount", "sideways", JijiPaymentOrderSortByCreatedAt, JijiPaymentOrderSortOrderDesc},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotBy, gotOrder := NormalizeJijiPaymentOrderSort(tt.sortBy, tt.sortOrder)
			require.Equal(t, tt.wantBy, gotBy)
			require.Equal(t, tt.wantOrder, gotOrder)
		})
	}
}

func TestAdminListOrders_IncrementalUpdatedAfterAndStableSort(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentService{entClient: client}

	user, err := client.User.Create().
		SetEmail("jiji-orders@example.com").
		SetPasswordHash("hash").
		SetUsername("jiji-orders-user").
		Save(ctx)
	require.NoError(t, err)

	base := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)

	createOrder := func(seq int, createdAt, updatedAt time.Time) *dbent.PaymentOrder {
		t.Helper()
		o, createErr := client.PaymentOrder.Create().
			SetUserID(user.ID).
			SetUserEmail(user.Email).
			SetUserName(user.Username).
			SetAmount(10).
			SetPayAmount(10).
			SetFeeRate(0).
			SetRechargeCode(fmt.Sprintf("CODE-%d", seq)).
			SetOutTradeNo(fmt.Sprintf("sub2_jiji_inc_%d", seq)).
			SetPaymentType(payment.TypeAlipay).
			SetPaymentTradeNo(fmt.Sprintf("trade-%d", seq)).
			SetOrderType(payment.OrderTypeBalance).
			SetStatus(OrderStatusCompleted).
			SetExpiresAt(base.Add(time.Hour)).
			SetClientIP("127.0.0.1").
			SetSrcHost("api.example.com").
			SetCreatedAt(createdAt).
			SetUpdatedAt(updatedAt).
			Save(ctx)
		require.NoError(t, createErr)
		return o
	}

	// o1: created earliest, but refunded/updated latest (must appear first in updated_at DESC)
	o1 := createOrder(1, base.Add(-48*time.Hour), base.Add(3*time.Minute))
	// o2 & o3: identical updated_at == base (exact boundary & tie-breaker test)
	o2 := createOrder(2, base.Add(-24*time.Hour), base)
	o3 := createOrder(3, base.Add(-12*time.Hour), base)
	// o4: updated strictly before base (must be excluded when updated_after == base)
	o4 := createOrder(4, base.Add(-1*time.Hour), base.Add(-time.Second))

	t.Run("default sort is created_at desc id desc", func(t *testing.T) {
		orders, total, listErr := svc.AdminListOrders(ctx, 0, OrderListParams{Page: 1, PageSize: 10})
		require.NoError(t, listErr)
		require.Equal(t, 4, total)
		require.Equal(t, []int64{o4.ID, o3.ID, o2.ID, o1.ID}, collectOrderIDs(orders))
	})

	t.Run("updated_at desc with updated_after inclusive boundary and id desc tie-breaker", func(t *testing.T) {
		after := base
		orders, total, listErr := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         1,
			PageSize:     10,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderDesc,
			UpdatedAfter: &after,
		})
		require.NoError(t, listErr)
		require.Equal(t, 3, total)
		require.Equal(t, []int64{o1.ID, o3.ID, o2.ID}, collectOrderIDs(orders))
	})

	t.Run("updated_at asc with id asc tie-breaker", func(t *testing.T) {
		after := base
		orders, total, listErr := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         1,
			PageSize:     10,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderAsc,
			UpdatedAfter: &after,
		})
		require.NoError(t, listErr)
		require.Equal(t, 3, total)
		require.Equal(t, []int64{o2.ID, o3.ID, o1.ID}, collectOrderIDs(orders))
	})

	t.Run("sub-microsecond updated_after ceils to next microsecond so earlier microsecond row is excluded", func(t *testing.T) {
		after := base.Add(time.Nanosecond)
		orders, total, listErr := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         1,
			PageSize:     10,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderDesc,
			UpdatedAfter: &after,
		})
		require.NoError(t, listErr)
		require.Equal(t, 1, total)
		require.Equal(t, []int64{o1.ID}, collectOrderIDs(orders))
	})

	t.Run("updated_after converts non-UTC timezone to UTC instant", func(t *testing.T) {
		shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
		afterInShanghai := base.In(shanghai)
		orders, total, listErr := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         1,
			PageSize:     10,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderDesc,
			UpdatedAfter: &afterInShanghai,
		})
		require.NoError(t, listErr)
		require.Equal(t, 3, total)
		require.Equal(t, []int64{o1.ID, o3.ID, o2.ID}, collectOrderIDs(orders))
	})

	t.Run("pagination across pages with updated_at desc", func(t *testing.T) {
		after := base
		page1, total1, err1 := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         1,
			PageSize:     2,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderDesc,
			UpdatedAfter: &after,
		})
		require.NoError(t, err1)
		require.Equal(t, 3, total1)
		require.Equal(t, []int64{o1.ID, o3.ID}, collectOrderIDs(page1))

		page2, total2, err2 := svc.AdminListOrders(ctx, 0, OrderListParams{
			Page:         2,
			PageSize:     2,
			SortBy:       JijiPaymentOrderSortByUpdatedAt,
			SortOrder:    JijiPaymentOrderSortOrderDesc,
			UpdatedAfter: &after,
		})
		require.NoError(t, err2)
		require.Equal(t, 3, total2)
		require.Equal(t, []int64{o2.ID}, collectOrderIDs(page2))
	})
}

func collectOrderIDs(orders []*dbent.PaymentOrder) []int64 {
	ids := make([]int64, 0, len(orders))
	for _, o := range orders {
		ids = append(ids, o.ID)
	}
	return ids
}
