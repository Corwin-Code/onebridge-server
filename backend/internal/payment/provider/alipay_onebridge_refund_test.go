package provider

import (
	"context"
	"slices"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/smartwalle/alipay/v3"
)

// The refund receipt needs the time Alipay completed the refund. Alipay sends
// it only when the query asks for it, and the stub does the same.
func TestOneBridgeAlipayRefundQueryAsksForTheRefundTime(t *testing.T) {
	original := alipayTradeFastPayRefundQuery
	t.Cleanup(func() { alipayTradeFastPayRefundQuery = original })
	const order, refund, seller = "order-1", "order-1-refund-100", "2088000000000000"
	alipayTradeFastPayRefundQuery = func(_ context.Context, _ *alipay.Client, p alipay.TradeFastPayRefundQuery) (*alipay.TradeFastPayRefundQueryRsp, error) {
		reply := alipay.TradeFastPayRefundQueryRsp{Error: alipay.Error{Code: alipay.CodeSuccess, Msg: "Success"}, TradeNo: "2026122422001400000000000001",
			OutTradeNo: p.OutTradeNo, OutRequestNo: p.OutRequestNo, RefundAmount: "1.00", RefundStatus: alipayRefundStatusSucc}
		if slices.Contains(p.QueryOptions, "gmt_refund_pay") {
			reply.GMTRefundPay = "2026-12-24 10:00:00"
		}
		return &reply, nil
	}
	p := &Alipay{client: &alipay.Client{}, config: map[string]string{"sellerId": seller}}
	got, err := p.QueryRefund(context.Background(), payment.RefundQueryRequest{OrderID: order, RefundID: refund})
	if err != nil {
		t.Fatal(err)
	}
	r := got.NativeReceipt
	if got.Status != payment.ProviderStatusSuccess || r == nil {
		t.Fatalf("a completed refund produced no receipt: %+v", got)
	}
	if r.OrderID != order || r.Merchant != seller || r.AmountFen != 100 || r.Currency != "CNY" || r.PaidAt != "2026-12-24T10:00:00+08:00" {
		t.Fatalf("receipt %+v", r)
	}
}
