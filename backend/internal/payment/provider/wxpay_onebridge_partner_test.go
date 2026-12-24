package provider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	partner "github.com/wechatpay-apiv3/wechatpay-go/services/partnerpayments"
	"io"
	"net/http"
	"strings"
	"testing"
)

type partnerGateway func(*http.Request) (*http.Response, error)

func (f partnerGateway) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A partner order reports REFUND from its first refund on. The second partial
// refund of that order, and a retry of a first refund whose acceptance was not
// recorded, must still reach the channel with the order total.
func TestOneBridgePartnerRefundOfAnOrderAlreadyRefunded(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state, merchant string
		sent            bool
	}{
		{"SUCCESS", "shop", true},
		{"REFUND", "shop", true},
		{"NOTPAY", "shop", false},
		{"CLOSED", "shop", false},
		{"REFUND", "other", false},
	} {
		t.Run(tc.state+"/"+tc.merchant, func(t *testing.T) {
			var refund []byte
			gateway := partnerGateway(func(r *http.Request) (*http.Response, error) {
				var body string
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v3/pay/partner/transactions/out-trade-no/order-1":
					body = fmt.Sprintf(`{"sp_appid":"application","sp_mchid":"provider","sub_mchid":%q,"out_trade_no":"order-1","transaction_id":"4200000000000000000000000001","trade_type":"NATIVE","trade_state":%q,"success_time":"2026-12-24T10:00:00+08:00","amount":{"total":200,"payer_total":200,"currency":"CNY","payer_currency":"CNY"}}`, tc.merchant, tc.state)
				case r.Method == http.MethodPost && r.URL.Path == "/v3/refund/domestic/refunds":
					refund, _ = io.ReadAll(r.Body)
					body = `{"refund_id":"50300000000000000000000000001","out_refund_no":"order-1-refund-2","transaction_id":"4200000000000000000000000001","out_trade_no":"order-1","channel":"ORIGINAL","user_received_account":"fixture","create_time":"2026-12-24T10:01:00+08:00","status":"PROCESSING","amount":{"total":200,"refund":100,"payer_total":200,"payer_refund":100,"settlement_refund":100,"settlement_total":200,"discount_refund":0,"currency":"CNY"}}`
				default:
					t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "Request-Id": {"fixture"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			client, err := core.NewClient(context.Background(), option.WithMerchantCredential("provider", "serial", key),
				option.WithHTTPClient(&http.Client{Transport: gateway}), option.WithoutValidator())
			if err != nil {
				t.Fatal(err)
			}
			w := &Wxpay{config: map[string]string{"mchId": "provider", "appId": "application", "subMchId": "shop"}, coreClient: client}
			res, err := w.Refund(context.Background(), payment.RefundRequest{OrderID: "order-1", Amount: "1.00", ExternalRefundID: "order-1-refund-2", Reason: "fixture"})
			if !tc.sent {
				if err == nil || refund != nil {
					t.Fatalf("refunded an order that is not this merchant's paid order: %+v %v", res, err)
				}
				return
			}
			if err != nil || res.RefundID != "order-1-refund-2" {
				t.Fatalf("refund not requested: %+v %v", res, err)
			}
			var got struct {
				Merchant string `json:"sub_mchid"`
				Order    string `json:"out_trade_no"`
				Refund   string `json:"out_refund_no"`
				Amount   struct {
					Refund, Total int64
					Currency      string
				}
			}
			if err = json.Unmarshal(refund, &got); err != nil {
				t.Fatal(err)
			}
			if got.Merchant != "shop" || got.Order != "order-1" || got.Refund != "order-1-refund-2" || got.Amount.Refund != 100 || got.Amount.Total != 200 || got.Amount.Currency != "CNY" {
				t.Fatalf("refund request %s", refund)
			}
		})
	}
}

func TestOneBridgePartnerMerchantAndNativeReceipt(t *testing.T) {
	w := &Wxpay{config: map[string]string{"mchId": "provider", "appId": "application", "subMchId": "shop"}}
	tx := &partner.Transaction{SpMchid: core.String("provider"), SpAppid: core.String("application"), SubMchid: core.String("shop"), TradeType: core.String("NATIVE"), OutTradeNo: core.String("order"), TransactionId: core.String("provider-sale"), Amount: &partner.TransactionAmount{Total: core.Int64(10000), Currency: core.String("CNY")}}
	proof, e := w.partnerProof(tx)
	if e != nil || proof.Merchant != "shop" || proof.AmountFen != 10000 {
		t.Fatal(proof, e)
	}
	for _, bad := range []func(*partner.Transaction){func(v *partner.Transaction) { v.SubMchid = core.String("other") }, func(v *partner.Transaction) { v.SpAppid = core.String("other") }, func(v *partner.Transaction) { v.SpMchid = core.String("other") }, func(v *partner.Transaction) { v.TradeType = core.String("H5") }} {
		copy := *tx
		bad(&copy)
		if _, e := w.partnerProof(&copy); e == nil {
			t.Fatal("wrong merchant or payment scene accepted")
		}
	}
}
