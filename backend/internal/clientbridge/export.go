package clientbridge

import (
	"context"
	"encoding/csv"
	"io"
	"strings"
	"time"
)

// Stream a bounded time interval ordered by time and request ID. Decimal strings
// preserve all eight digits. Usage is charged at the rates in force when the
// request ends and has no tariff version. A request from before every tool was
// billed after use was held against a frozen price, and its row names the
// version of that price.
func (s *Store) ExportUsage(ctx context.Context, user int64, from, to time.Time, dest io.Writer) error {
	if !to.After(from) || to.Sub(from) > 32*24*time.Hour {
		return fault(400, "invalid_date_range")
	}
	rows, e := s.db.QueryContext(ctx, `SELECT * FROM (
 SELECT r.request_id,t.tool,t.model,r.tariff_version,r.state,COALESCE(r.captured_units::text,''),COALESCE((r.captured_units::numeric/100000000)::numeric(20,8)::text,''),r.created_at AS at
 FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE r.user_id=$1 AND r.created_at>=$2 AND r.created_at<$3
 UNION ALL SELECT request_id,COALESCE(tool,''),COALESCE(model,'unknown'),'','settled',charged_units::text,(charged_units::numeric/100000000)::numeric(20,8)::text,occurred_at
 FROM ob_native_usage WHERE user_id=$1 AND occurred_at>=$2 AND occurred_at<$3) usage ORDER BY at,request_id`, user, from, to)
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	w := csv.NewWriter(dest)
	if e = w.Write([]string{"request_id", "tool", "model", "tariff_version", "state", "charged_units", "charged_CNY", "created_at"}); e != nil {
		return e
	}
	for rows.Next() {
		var row [8]string
		var ts time.Time
		if e = rows.Scan(&row[0], &row[1], &row[2], &row[3], &row[4], &row[5], &row[6], &ts); e != nil {
			return e
		}
		for i, value := range row {
			trim := strings.TrimLeft(value, " \t\r\n")
			if trim != "" && strings.ContainsAny(trim[:1], "=+-@") {
				row[i] = "'" + value
			}
		}
		row[7] = ts.UTC().Format(time.RFC3339)
		if e = w.Write(row[:]); e != nil {
			return e
		}
	}
	w.Flush()
	if e = rows.Err(); e != nil {
		return e
	}
	return w.Error()
}
