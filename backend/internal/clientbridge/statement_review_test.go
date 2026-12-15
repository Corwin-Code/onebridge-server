package clientbridge

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const reviewHeader = "\ufeffTime,API Key Name,Model,Inbound Endpoint,Input Tokens,Cache Read Tokens,Cache Creation Tokens,Output Tokens,Billed Cost (USD),IP Address\r\n"
const reviewRow = "2026-01-02T02:00:01Z,test-label,sample-1,/v1/responses,0,30,0,2,0.00000700,192.0.2.1\r\n"
const reviewAttempt = `{"attempt_id":"00000000-0000-4000-8000-000000000001","supplier_account_id":3,"tariff_version":"a","model":"sample-1","final_protocol":"responses","dispatched_at":"2026-01-02T10:00:00+08:00","input_tokens":30,"cache_read_tokens":30,"output_tokens":2}`

func testScope() StatementScope {
	start := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	return StatementScope{Account: 3, Version: "a", Model: "sample-1", Label: "test-label", Currency: "USD", Start: start, End: start.Add(time.Hour), Window: 2, Input: "1", Read: "0.1", Output: "2"}
}
func TestStatementCandidatesNeverSettle(t *testing.T) {
	other := strings.Replace(reviewAttempt, "000000000001", "000000000002", 1)
	for _, tc := range []struct{ name, records, attempts, want string }{
		{"hot", reviewRow, reviewAttempt, "candidate_only"},
		{"cold", strings.Replace(strings.Replace(reviewRow, ",0,30,", ",30,0,", 1), "00000700", "00003400", 1), strings.Replace(reviewAttempt, `"cache_read_tokens":30`, `"cache_read_tokens":0`, 1), "candidate_only"},
		{"same time", reviewRow, reviewAttempt + "," + other, "ambiguous"},
		{"duplicate export", reviewRow + reviewRow, reviewAttempt, "ambiguous"},
		{"different account", reviewRow, strings.Replace(reviewAttempt, `"supplier_account_id":3`, `"supplier_account_id":4`, 1), "no_candidate"},
		{"wrong snapshot", reviewRow, strings.Replace(reviewAttempt, `"tariff_version":"a"`, `"tariff_version":"b"`, 1), "no_candidate"},
		{"outside window", strings.Replace(reviewRow, "00:01Z", "00:03Z", 1), reviewAttempt, "no_candidate"},
		{"missing receipt", reviewRow, strings.Replace(reviewAttempt, `"input_tokens":30`, `"input_tokens":null`, 1), "no_candidate"},
		{"missing attempt", reviewRow, "", "no_candidate"},
		{"creation", strings.Replace(reviewRow, ",30,0,2", ",30,1,2", 1), reviewAttempt, "unsupported_cache_write"},
		{"delta", strings.Replace(reviewRow, "00000700", "00000701", 1), reviewAttempt, "amount_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rv, e := ReviewStatement(testScope(), []byte(reviewHeader+tc.records), []byte("["+tc.attempts+"]"))
			require.NoError(t, e)
			require.NotEmpty(t, rv.Lines)
			for _, line := range rv.Lines {
				require.Equal(t, tc.want, line.Result)
				require.Equal(t, tc.want == "candidate_only", line.Attempt != "")
			}
			if tc.name == "delta" {
				require.Equal(t, "0.00000001", rv.Lines[0].Difference)
			}
			if tc.name == "missing receipt" {
				require.Equal(t, 1, rv.Incomplete)
			}
			if tc.name == "outside window" {
				require.Equal(t, 1, rv.Missing)
			}
			raw, e := json.Marshal(rv)
			require.NoError(t, e)
			for _, word := range []string{"192.0.2.", "test-label", "statement_id", "response_id", "api_key", "recorded"} {
				require.NotContains(t, string(raw), word)
			}
		})
	}
}

func TestStatementRejectsAmbiguousInput(t *testing.T) {
	for _, s := range []string{
		strings.Replace(reviewRow, ",30,0,", ",30,,", 1),
		strings.Replace(reviewRow, "0.00000700", "-0.00000700", 1),
		strings.Replace(reviewRow, "0.00000700", "1e-6", 1),
		strings.Replace(reviewRow, "0.00000700", "0.000007001", 1),
		strings.Replace(reviewRow, ",30,", ",-30,", 1),
		strings.Replace(reviewRow, "Z,", ",", 1),
	} {
		_, err := ReviewStatement(testScope(), []byte(reviewHeader+s), []byte("[]"))
		require.Error(t, err)
	}
	for _, h := range []string{strings.Replace(reviewHeader, "USD", "CNY", 1), strings.Replace(reviewHeader, "IP Address", "Model", 1), strings.Replace(reviewHeader, "Input Tokens", "Total Input Tokens", 1)} {
		_, err := ReviewStatement(testScope(), []byte(h+reviewRow), []byte("[]"))
		require.Error(t, err)
	}
	_, err := ReviewStatement(testScope(), []byte(reviewHeader+reviewRow), []byte("["+reviewAttempt+","+reviewAttempt+"]"))
	require.Error(t, err)
}

func TestStatementScopeAndRounding(t *testing.T) {
	s := testScope()
	s.Read = "0.0005"
	data := reviewHeader + strings.Replace(reviewRow, "test-label", "other", 1) + strings.Replace(reviewRow, "00000700", "00000402", 1)
	result, err := ReviewStatement(s, []byte(data), []byte("["+reviewAttempt+"]"))
	require.NoError(t, err)
	require.Equal(t, 1, result.Excluded)
	require.Equal(t, "0.00000402", result.Total)
	require.Equal(t, "candidate_only", result.Lines[0].Result)
	require.Equal(t, 3, result.Lines[0].Row)
}
