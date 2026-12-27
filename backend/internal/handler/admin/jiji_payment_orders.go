package admin

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// jijiStrictRFC3339NanoPattern rejects non-standard inputs accepted by Go's
// time.Parse(time.RFC3339Nano, ...) such as single-digit hours, comma decimal
// separators, >9 fractional digits, or out-of-range offsets like +24:00/+08:60.
var jijiStrictRFC3339NanoPattern = regexp.MustCompile(
	`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`,
)

type jijiAdminPaymentOrderListData struct {
	response.PaginatedData
	SortBy       string `json:"sort_by"`
	SortOrder    string `json:"sort_order"`
	UpdatedAfter string `json:"updated_after,omitempty"`
}

func parseJijiAdminOrderQuery(c *gin.Context) (sortBy, sortOrder string, updatedAfter *time.Time, ok bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		response.BadRequest(c, "Invalid query parameters")
		return "", "", nil, false
	}

	sortBy, sortOrder = service.NormalizeJijiPaymentOrderSort(query.Get("sort_by"), query.Get("sort_order"))
	if vals, exists := query["updated_after"]; exists {
		if len(vals) != 1 {
			response.BadRequest(c, "Invalid updated_after: must specify a single RFC3339 timestamp")
			return "", "", nil, false
		}
		raw := strings.TrimSpace(vals[0])
		if !jijiStrictRFC3339NanoPattern.MatchString(raw) {
			response.BadRequest(c, "Invalid updated_after: must be strict RFC3339/RFC3339Nano timestamp")
			return "", "", nil, false
		}
		parsed, parseErr := time.Parse(time.RFC3339Nano, raw)
		if parseErr != nil {
			response.BadRequest(c, "Invalid updated_after: must be strict RFC3339/RFC3339Nano timestamp")
			return "", "", nil, false
		}
		utc := parsed.UTC()
		updatedAfter = &utc
	}
	return sortBy, sortOrder, updatedAfter, true
}

func respondJijiAdminOrderList(c *gin.Context, orders []*dbent.PaymentOrder, total int, page, pageSize int, sortBy, sortOrder string, updatedAfter *time.Time) {
	effectivePageSize := service.NormalizeJijiPaymentOrderPageSize(pageSize)
	data := jijiAdminPaymentOrderListData{
		PaginatedData: response.NewPaginatedData(sanitizeAdminPaymentOrdersForResponse(orders), int64(total), page, effectivePageSize),
		SortBy:        sortBy,
		SortOrder:     sortOrder,
	}
	if updatedAfter != nil {
		data.UpdatedAfter = updatedAfter.UTC().Format(time.RFC3339Nano)
	}
	response.Success(c, data)
}
