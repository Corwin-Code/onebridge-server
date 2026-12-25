package provider

import (
	"context"
	"errors"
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

// Alipay signs a refused refund like any other reply, and the SDK hands it
// back without an error. Only a clean reply is an accepted request. A refusal
// leaves the refund to be confirmed by a query, and only the one that Alipay
// documents as beyond retry closes the request.
func TestOneBridgeAlipayRefundRequestRefused(t *testing.T) {
	original := alipayTradeRefund
	t.Cleanup(func() { alipayTradeRefund = original })
	const order, refund = "order-1", "order-1-refund-100"
	accepted := alipay.Error{Code: alipay.CodeSuccess, Msg: "Success"}
	refused := func(reason string) alipay.Error {
		return alipay.Error{Code: "40004", Msg: "Business Failed", SubCode: reason, SubMsg: "fixture"}
	}
	for _, tc := range []struct {
		name           string
		reply          alipay.TradeRefundRsp
		status         string
		failed, closed bool
	}{
		{"paid out", alipay.TradeRefundRsp{Error: accepted, FundChange: "Y"}, payment.ProviderStatusSuccess, false, false},
		{"accepted", alipay.TradeRefundRsp{Error: accepted, FundChange: "N"}, payment.ProviderStatusPending, false, false},
		{"seller balance", alipay.TradeRefundRsp{Error: refused("ACQ.SELLER_BALANCE_NOT_ENOUGH")}, payment.ProviderStatusPending, true, false},
		{"system error", alipay.TradeRefundRsp{Error: refused("ACQ.SYSTEM_ERROR")}, payment.ProviderStatusPending, true, false},
		{"trade closed", alipay.TradeRefundRsp{Error: refused("ACQ.TRADE_HAS_CLOSE")}, payment.ProviderStatusPending, true, false},
		{"gateway unavailable", alipay.TradeRefundRsp{Error: alipay.Error{Code: alipay.CodeUnknowError, Msg: "Service Currently Unavailable", SubCode: "isp.unknow-error"}}, payment.ProviderStatusPending, true, false},
		{"past the refund period", alipay.TradeRefundRsp{Error: refused("ACQ.TRADE_HAS_FINISHED")}, payment.ProviderStatusPending, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			alipayTradeRefund = func(_ context.Context, _ *alipay.Client, p alipay.TradeRefund) (*alipay.TradeRefundRsp, error) {
				if p.OutTradeNo != order || p.OutRequestNo != refund || p.RefundAmount != "1.00" {
					t.Errorf("refund request %+v", p)
				}
				reply := tc.reply
				return &reply, nil
			}
			p := &Alipay{client: &alipay.Client{}}
			got, err := p.Refund(context.Background(), payment.RefundRequest{OrderID: order, ExternalRefundID: refund, Amount: "1.00", Reason: "fixture"})
			if got == nil || got.RefundID != refund || got.Status != tc.status || got.Closed != tc.closed {
				t.Fatalf("reply %+v", got)
			}
			var reason alipay.Error
			if tc.failed != (err != nil) || (tc.failed && (!errors.As(err, &reason) || reason.SubCode != tc.reply.SubCode)) {
				t.Fatalf("error %v", err)
			}
		})
	}
}
