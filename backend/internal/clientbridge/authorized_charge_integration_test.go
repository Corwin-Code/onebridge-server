//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPrivateAuthorizedOutput(t *testing.T) {
	for _, tc := range []struct {
		tool      string
		output    int64
		viaReview bool
	}{{"codex_cli", 65, false}, {"workbuddy", 778, true}, {"codex_cli", 691, false}} {
		t.Run(fmt.Sprintf("%s-%d", tc.tool, tc.output), func(t *testing.T) {
			ctx := context.Background()
			s := integrationStore(t)
			c, w, b := stagePair(t, s)
			if tc.tool == "workbuddy" {
				c, w = w, c
			}
			seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
			require.NoError(t, ArmPilot(ctx, s.db, b))
			n, err := preparePilot(s, c)
			require.NoError(t, err)
			other, err := preparePilot(s, w)
			require.NoError(t, err)
			require.NoError(t, sendPilot(s, n))
			require.NoError(t, s.RecordPilotTransport(ctx, n.ID, 200, "trace"))
			require.EqualValues(t, 64, n.Cap)
			raw := json.RawMessage(fmt.Sprintf(`{"object":"response","id":"response_1","model":"sample-1","status":"completed","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":60},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":16}}}`, tc.output))
			m := NewMeter(n, time.Now())
			require.NoError(t, m.JSON(raw))
			r, err := m.Receipt()
			require.NoError(t, err)
			require.Equal(t, 4600+tc.output*400, r.RetailUnits)
			if tc.viaReview {
				require.NoError(t, s.MarkUncertain(ctx, n.ID))
				_, err = ReviewUsage(ctx, s.db, ReviewedUsage{Request: n.RequestID, Version: n.Version, Account: 9, Native: raw}, true)
				require.NoError(t, err)
			}
			// Replayed terminal evidence cannot charge twice or consume another slot.
			errs := make(chan error, 8)
			for range cap(errs) {
				go func() { errs <- s.Settle(ctx, n.ID, r) }()
			}
			for range cap(errs) {
				require.NoError(t, <-errs)
			}
			require.Error(t, sendPilot(s, other))
			require.NoError(t, s.Settle(ctx, other.ID, nil))
			for _, route := range []PrivateRoute{c, w} {
				_, err = preparePilot(s, route)
				require.Error(t, err)
			}
			var held, reported, charged, observed int64
			var anomaly string
			require.NoError(t, s.db.QueryRow(`SELECT held_paid+held_grant,reported_units,captured_units,output_tokens,evidence_anomaly FROM ob_reservations WHERE id=$1 AND state='settled'`, n.ID).Scan(&held, &reported, &charged, &observed, &anomaly))
			if tc.output == 65 {
				require.Less(t, reported, held)
			} else {
				require.Greater(t, reported, held)
			}
			require.Equal(t, r.RetailUnits, reported)
			require.EqualValues(t, 30200, charged)
			require.Equal(t, tc.output, observed)
			require.Equal(t, "supplier_bound_exceeded", anomaly)
			var attempts, matches, exceptions, enabled int
			require.NoError(t, s.db.QueryRow(`SELECT (SELECT count(*) FROM ob_pilot_attempts),(SELECT count(*) FROM ob_pilot_matches),(SELECT count(*) FROM ob_receipt_discrepancies),(SELECT count(*) FROM ob_routes WHERE enabled)`).Scan(&attempts, &matches, &exceptions, &enabled))
			require.Equal(t, []int{1, 0, 1, 0}, []int{attempts, matches, exceptions, enabled})
			var base string
			require.NoError(t, s.db.QueryRow("SELECT base_version FROM ob_pilot_attempts WHERE reservation_id=$1", n.ID).Scan(&base))
			audit, err := PilotAudit(ctx, s.db, base)
			require.NoError(t, err)
			var rows []map[string]any
			require.NoError(t, json.Unmarshal(audit, &rows))
			require.Len(t, rows, 1)
			row := rows[0]
			require.EqualValues(t, 64, row["authorized_output_tokens"])
			require.EqualValues(t, tc.output-64, row["excess_output_tokens"])
			require.Equal(t, fmt.Sprint(reported-charged), row["waived_retail_units"])
			require.Equal(t, fmt.Sprint((tc.output-64)*200), row["estimated_excess_cost_units"])
			require.Nil(t, row["cost_units"])
			summary, err := s.Summary(ctx, 1)
			require.NoError(t, err)
			require.Equal(t, "999969800", summary.Available)
			require.Equal(t, "0", summary.Held)
			public, err := s.WebsiteCatalog(ctx)
			require.NoError(t, err)
			require.Empty(t, public.Items)
			require.Len(t, public.Reference.Items, 50)
		})
	}
}

func TestPrivateInvalidOverrunEvidence(t *testing.T) {
	for _, input := range []int64{100, 123456} {
		t.Run(fmt.Sprint(input), func(t *testing.T) {
			ctx := context.Background()
			s := integrationStore(t)
			c, _, b := stagePair(t, s)
			seedFunds(t, s, 1, 0, UnitsPerYuan)
			require.NoError(t, ArmPilot(ctx, s.db, b))
			n, err := preparePilot(s, c)
			require.NoError(t, err)
			require.NoError(t, sendPilot(s, n))
			read, out := int64(60), n.Cap+1
			// One unit off, or an unknown input price band. Neither is safe to bill.
			cost := (input-read)*100 + read*10 + out*400
			if input == 100 {
				cost++
			}
			bad := &Receipt{Reference: "outside", RetailUnits: cost, Metering: Metering{Input: &input, CacheRead: &read, Output: &out}}
			wantFault(t, s.Settle(ctx, n.ID, bad), "settlement_conflict")
			var ok bool
			require.NoError(t, s.db.QueryRow(`SELECT state='pending_evidence' AND captured_units IS NULL AND NOT EXISTS(SELECT FROM ob_routes WHERE enabled) FROM ob_reservations WHERE id=$1`, n.ID).Scan(&ok))
			require.True(t, ok)
		})
	}
}

func TestReleasedOverrunStopsSiblingsWithoutRebilling(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	c, _, b := stagePair(t, s)
	seedFunds(t, s, 1, UnitsPerYuan, 0)
	require.NoError(t, ArmPilot(ctx, s.db, b))
	n, err := preparePilot(s, c)
	require.NoError(t, err)
	require.NoError(t, sendPilot(s, n))
	require.NoError(t, s.MarkUncertain(ctx, n.ID))
	_, err = s.db.Exec("UPDATE ob_reservations SET deadline=now()-interval '1 second' WHERE id=$1", n.ID)
	require.NoError(t, err)
	require.NoError(t, s.ReleaseExpired(ctx, 1))
	for range 2 {
		_, err = ReviewUsage(ctx, s.db, ReviewedUsage{Request: n.RequestID, Version: n.Version, Account: 9, Native: json.RawMessage(`{"object":"response","id":"late_01","model":"sample-1","status":"completed","usage":{"input_tokens":100,"output_tokens":65,"input_tokens_details":{"cached_tokens":60}}}`)}, true)
		wantFault(t, err, "settlement_conflict")
	}
	var ok bool
	require.NoError(t, s.db.QueryRow(`SELECT state='released' AND captured_units=0
	AND (SELECT count(*) FROM ob_receipt_discrepancies)=1
	AND NOT EXISTS(SELECT FROM ob_routes WHERE enabled) FROM ob_reservations WHERE id=$1`, n.ID).Scan(&ok))
	require.True(t, ok)
	summary, err := s.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "100000000", summary.Available)
	require.Equal(t, "0", summary.Held)
}
