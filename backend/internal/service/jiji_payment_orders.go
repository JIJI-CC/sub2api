package service

import (
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
)

const (
	JijiPaymentOrderSortByCreatedAt = "created_at"
	JijiPaymentOrderSortByUpdatedAt = "updated_at"

	JijiPaymentOrderSortOrderDesc = "desc"
	JijiPaymentOrderSortOrderAsc  = "asc"
)

// NormalizeJijiPaymentOrderPageSize returns the effective page size enforced by
// AdminListOrders so handler pagination metadata stays aligned with SQL LIMIT.
func NormalizeJijiPaymentOrderPageSize(pageSize int) int {
	size, _ := applyPagination(pageSize, 1)
	return size
}

// NormalizeJijiPaymentOrderSort validates sort_by and sort_order against the
// allowlist and falls back to created_at DESC for empty or unknown values.
func NormalizeJijiPaymentOrderSort(sortBy, sortOrder string) (string, string) {
	normalizedBy := JijiPaymentOrderSortByCreatedAt
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case JijiPaymentOrderSortByUpdatedAt:
		normalizedBy = JijiPaymentOrderSortByUpdatedAt
	}

	normalizedOrder := JijiPaymentOrderSortOrderDesc
	switch strings.ToLower(strings.TrimSpace(sortOrder)) {
	case JijiPaymentOrderSortOrderAsc:
		normalizedOrder = JijiPaymentOrderSortOrderAsc
	}

	return normalizedBy, normalizedOrder
}

// ceilJijiTimeToMicrosecond aligns sub-microsecond timestamps upward to
// PostgreSQL TIMESTAMPTZ microsecond precision so updated_at >= lowerBound
// never includes rows strictly older than the requested lower bound.
func ceilJijiTimeToMicrosecond(t time.Time) time.Time {
	utc := t.UTC()
	if utc.Nanosecond()%int(time.Microsecond) == 0 {
		return utc
	}
	return utc.Truncate(time.Microsecond).Add(time.Microsecond)
}

func applyJijiAdminOrderFilters(q *dbent.PaymentOrderQuery, p OrderListParams) *dbent.PaymentOrderQuery {
	if p.UpdatedAfter != nil {
		q = q.Where(paymentorder.UpdatedAtGTE(ceilJijiTimeToMicrosecond(*p.UpdatedAfter)))
	}
	return q
}

func jijiAdminOrderOrdering(p OrderListParams) []paymentorder.OrderOption {
	sortBy, sortOrder := NormalizeJijiPaymentOrderSort(p.SortBy, p.SortOrder)
	fieldName := paymentorder.FieldCreatedAt
	if sortBy == JijiPaymentOrderSortByUpdatedAt {
		fieldName = paymentorder.FieldUpdatedAt
	}
	if sortOrder == JijiPaymentOrderSortOrderAsc {
		return []paymentorder.OrderOption{
			dbent.Asc(fieldName),
			dbent.Asc(paymentorder.FieldID),
		}
	}
	return []paymentorder.OrderOption{
		dbent.Desc(fieldName),
		dbent.Desc(paymentorder.FieldID),
	}
}
