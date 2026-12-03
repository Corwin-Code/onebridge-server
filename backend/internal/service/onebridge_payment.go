package service

import (
	"context"
	"errors"
	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// OneBridgeProvider pins retries and callbacks to the originally selected
// merchant instance, including callbacks arriving after new orders are disabled.
func (s *PaymentService) OneBridgeProvider(ctx context.Context, instance int64, method string, newOrder bool) (payment.Provider, error) {
	inst, e := s.entClient.PaymentProviderInstance.Get(ctx, instance)
	if e != nil {
		return nil, e
	}
	allowed := (method == "wechat_native" && inst.ProviderKey == "wxpay") || (method == "alipay_qr" && inst.ProviderKey == "alipay")
	if !allowed || (newOrder && !inst.Enabled) {
		return nil, errors.New("unavailable OneBridge merchant instance")
	}
	return s.createProviderFromInstance(ctx, inst)
}
