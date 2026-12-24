package provider

import (
	"context"
	"errors"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	partner "github.com/wechatpay-apiv3/wechatpay-go/services/partnerpayments"
	native "github.com/wechatpay-apiv3/wechatpay-go/services/partnerpayments/native"
	"net/http"
	"strings"
)

func (w *Wxpay) subMerchant() *string {
	v := strings.TrimSpace(w.config["subMchId"])
	if v == "" {
		return nil
	}
	return &v
}
func (w *Wxpay) receivingMerchant() string {
	if id := w.subMerchant(); id != nil {
		return *id
	}
	return w.config["mchId"]
}
func (w *Wxpay) partnerPrepay(ctx context.Context, c *core.Client, req payment.CreatePaymentRequest, notify string, fen int64) (*payment.CreatePaymentResponse, error) {
	svc := native.NativeApiService{Client: c}
	out, _, e := svc.Prepay(ctx, native.PrepayRequest{SpAppid: core.String(w.config["appId"]), SpMchid: core.String(w.config["mchId"]), SubMchid: w.subMerchant(), Description: core.String(req.Subject), OutTradeNo: core.String(req.OrderID), NotifyUrl: core.String(notify), Amount: &native.Amount{Total: core.Int64(fen), Currency: core.String("CNY")}})
	if e != nil {
		return nil, e
	}
	if out == nil || wxSV(out.CodeUrl) == "" {
		return nil, errors.New("partner prepay omitted native QR")
	}
	return &payment.CreatePaymentResponse{TradeNo: req.OrderID, QRCode: wxSV(out.CodeUrl)}, nil
}
func (w *Wxpay) partnerProof(tx *partner.Transaction) (*payment.NativeQRReceipt, error) {
	if tx == nil || wxSV(tx.SpMchid) != w.config["mchId"] || wxSV(tx.SpAppid) != w.config["appId"] || wxSV(tx.SubMchid) != w.receivingMerchant() || wxSV(tx.TradeType) != "NATIVE" || tx.Amount == nil || tx.Amount.Total == nil || wxSV(tx.Amount.Currency) != "CNY" || wxSV(tx.OutTradeNo) == "" || wxSV(tx.TransactionId) == "" {
		return nil, errors.New("partner payment identity or amount missing")
	}
	return &payment.NativeQRReceipt{OrderID: wxSV(tx.OutTradeNo), Merchant: wxSV(tx.SubMchid), Currency: "CNY", AmountFen: *tx.Amount.Total, PaidAt: wxSV(tx.SuccessTime)}, nil
}
func (w *Wxpay) partnerTransaction(ctx context.Context, c *core.Client, order string) (*partner.Transaction, error) {
	svc := native.NativeApiService{Client: c}
	tx, _, e := svc.QueryOrderByOutTradeNo(ctx, native.QueryOrderByOutTradeNoRequest{OutTradeNo: core.String(order), SpMchid: core.String(w.config["mchId"]), SubMchid: w.subMerchant()})
	if e != nil {
		return nil, e
	}
	if tx == nil || wxSV(tx.OutTradeNo) != order {
		return nil, errors.New("partner order mismatch")
	}
	return tx, nil
}

// The order total a refund request must repeat. An order reports REFUND from
// its first refund on, so a later refund, or a retry of the first one, has to
// find the total in that state too.
func (w *Wxpay) partnerTotalFen(ctx context.Context, c *core.Client, order string) (int64, error) {
	tx, e := w.partnerTransaction(ctx, c, order)
	if e != nil {
		return 0, e
	}
	if state := wxSV(tx.TradeState); state != wxpayTradeStateSuccess && state != wxpayTradeStateRefund {
		return 0, errors.New("partner payment not confirmed")
	}
	proof, e := w.partnerProof(tx)
	if e != nil {
		return 0, e
	}
	return proof.AmountFen, nil
}
func (w *Wxpay) partnerQuery(ctx context.Context, c *core.Client, order string) (*payment.QueryOrderResponse, error) {
	tx, e := w.partnerTransaction(ctx, c, order)
	if e != nil {
		return nil, e
	}
	status := mapWxState(wxSV(tx.TradeState))
	if status != payment.ProviderStatusPaid {
		return &payment.QueryOrderResponse{Status: status}, nil
	}
	proof, e := w.partnerProof(tx)
	if e != nil {
		return nil, e
	}
	return &payment.QueryOrderResponse{Status: status, TradeNo: wxSV(tx.TransactionId), PaidAt: proof.PaidAt, Amount: payment.FenToYuan(proof.AmountFen), NativeReceipt: proof}, nil
}
func (w *Wxpay) partnerNotify(ctx context.Context, r *http.Request) (*payment.PaymentNotification, error) {
	var tx partner.Transaction
	envelope, e := w.notifyHandler.ParseNotifyRequest(ctx, r, &tx)
	if e != nil {
		return nil, e
	}
	if envelope.EventType != wxpayEventTransactionSuccess || wxSV(tx.TradeState) != wxpayTradeStateSuccess {
		return nil, errors.New("unexpected partner event")
	}
	proof, e := w.partnerProof(&tx)
	if e != nil {
		return nil, e
	}
	return &payment.PaymentNotification{Status: payment.NotificationStatusSuccess, TradeNo: wxSV(tx.TransactionId), OrderID: proof.OrderID, Amount: payment.FenToYuan(proof.AmountFen), NativeReceipt: proof}, nil
}
