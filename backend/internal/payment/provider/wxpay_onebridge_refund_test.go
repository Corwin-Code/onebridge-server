package provider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
)

// WeChat ends a refund in SUCCESS or CLOSED. ABNORMAL is neither: the money
// waits in an intermediate account until the merchant deals with it, and the
// refund can still succeed. Only CLOSED, reported for this very refund of this
// very order, says that the request is over and nothing was paid out.
func TestOneBridgeWxpayRefundQueryTellsClosedFromAbnormal(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const order, refund = "order-1", "order-1-refund-2"
	for _, tc := range []struct {
		name, state, order, refund, status string
		closed                             bool
	}{
		{"paid out", "SUCCESS", order, refund, payment.ProviderStatusSuccess, false},
		{"in progress", "PROCESSING", order, refund, payment.ProviderStatusPending, false},
		{"abnormal", "ABNORMAL", order, refund, payment.ProviderStatusFailed, false},
		{"closed", "CLOSED", order, refund, payment.ProviderStatusFailed, true},
		{"closed for another order", "CLOSED", "order-9", refund, payment.ProviderStatusFailed, false},
		{"closed under another number", "CLOSED", order, "order-1-refund-9", payment.ProviderStatusFailed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := partnerGateway(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Path != "/v3/refund/domestic/refunds/"+refund || r.URL.Query().Get("sub_mchid") != "shop" {
					t.Errorf("unexpected call %s %s", r.Method, r.URL)
				}
				paid := ""
				if tc.state == "SUCCESS" {
					paid = `"success_time":"2026-12-24T10:02:00+08:00",`
				}
				body := fmt.Sprintf(`{"refund_id":"50300000000000000000000000001","out_refund_no":%q,"transaction_id":"4200000000000000000000000001","out_trade_no":%q,"channel":"ORIGINAL","user_received_account":"fixture",%s"create_time":"2026-12-24T10:01:00+08:00","status":%q,"amount":{"total":200,"refund":100,"payer_total":200,"payer_refund":100,"settlement_refund":100,"settlement_total":200,"discount_refund":0,"currency":"CNY"}}`,
					tc.refund, tc.order, paid, tc.state)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "Request-Id": {"fixture"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			client, err := core.NewClient(context.Background(), option.WithMerchantCredential("provider", "serial", key),
				option.WithHTTPClient(&http.Client{Transport: gateway}), option.WithoutValidator())
			if err != nil {
				t.Fatal(err)
			}
			w := &Wxpay{config: map[string]string{"mchId": "provider", "appId": "application", "subMchId": "shop"}, coreClient: client}
			got, err := w.QueryRefund(context.Background(), payment.RefundQueryRequest{OrderID: order, RefundID: refund, Amount: "1.00"})
			if err != nil {
				t.Fatal(err)
			}
			if got.RefundID != refund || got.Status != tc.status || got.Closed != tc.closed {
				t.Fatalf("status %q, closed %v", got.Status, got.Closed)
			}
			if paid := got.NativeReceipt != nil; paid != (tc.state == "SUCCESS") {
				t.Fatalf("receipt %+v for a refund reported as %s", got.NativeReceipt, tc.state)
			}
		})
	}
}
