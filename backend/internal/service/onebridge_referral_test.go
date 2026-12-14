//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

type signupReferralFixture struct {
	AffiliateRepository
	inviter int64
	calls   int
}

func (f *signupReferralFixture) EnsureUserAffiliate(context.Context, int64) (*AffiliateSummary, error) {
	return &AffiliateSummary{UserID: 1, InviterID: f.existing()}, nil
}
func (f *signupReferralFixture) existing() *int64 {
	if f.inviter == 0 {
		return nil
	}
	return &f.inviter
}
func (f *signupReferralFixture) GetAffiliateByCode(_ context.Context, code string) (*AffiliateSummary, error) {
	if code == "VALID01" {
		return &AffiliateSummary{UserID: 2}, nil
	}
	return &AffiliateSummary{UserID: 1}, nil
}
func (f *signupReferralFixture) BindInviter(_ context.Context, user, inviter int64) (bool, error) {
	if user != 1 || f.inviter != 0 {
		return false, nil
	}
	f.inviter = inviter
	f.calls++
	return true, nil
}

func TestOneBridgeReferralAttribution(t *testing.T) {
	ctx := context.Background()
	repo := new(signupReferralFixture)
	affiliates := &AffiliateService{repo: repo}
	auth := &AuthService{affiliateService: affiliates, cfg: &config.Config{}}
	auth.bindOAuthAffiliate(ctx, 1, "valid01")
	if repo.calls != 0 {
		t.Fatal("legacy opt-out ignored")
	}
	auth.cfg.OneBridge.Enabled = true
	auth.bindOAuthAffiliate(ctx, 1, "self")
	if repo.calls != 0 {
		t.Fatal("self referral accepted")
	}
	auth.bindOAuthAffiliate(ctx, 1, "valid01")
	auth.bindOAuthAffiliate(ctx, 1, "valid01")
	if repo.calls != 1 || repo.inviter != 2 || affiliates.IsEnabled(ctx) {
		t.Fatal("signup attribution must be independent of legacy payout")
	}
}
