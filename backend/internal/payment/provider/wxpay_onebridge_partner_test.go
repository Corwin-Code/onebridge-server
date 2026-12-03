package provider

import (
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	partner "github.com/wechatpay-apiv3/wechatpay-go/services/partnerpayments"
	"testing"
)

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
