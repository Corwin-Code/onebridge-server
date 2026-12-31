//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var giftText = strconv.FormatInt(SignupGiftUnits, 10)

type giftBench struct {
	t *testing.T
	s *Store
}

func newGiftBench(t *testing.T) giftBench { return giftBench{t, integrationStore(t)} }

func on() *bool  { v := true; return &v }
func off() *bool { v := false; return &v }
func units(yuan int64) *string {
	v := strconv.FormatInt(yuan*UnitsPerYuan, 10)
	return &v
}

func (b giftBench) save(change SignupGiftChange) SignupGift {
	b.t.Helper()
	gift, err := b.s.SetSignupGift(context.Background(), change)
	require.NoError(b.t, err)
	return gift
}

// start switches the campaign on from the state before any save.
func (b giftBench) start(budget *string) SignupGift {
	b.t.Helper()
	return b.save(SignupGiftChange{Enabled: on(), DailyBudget: budget, ExpectedEnabled: off()})
}

// signUp creates an account the given number of seconds after the campaign
// last started. A negative number is an account from before.
func (b giftBench) signUp(user int64, seconds int) {
	b.t.Helper()
	_, err := b.s.db.Exec(`INSERT INTO users(id,created_at) VALUES($1,(SELECT starts_at FROM ob_trial_campaigns WHERE signup)+make_interval(secs=>$2))
      ON CONFLICT(id) DO UPDATE SET created_at=excluded.created_at`, user, seconds)
	require.NoError(b.t, err)
}

func (b giftBench) give(user int64) {
	b.t.Helper()
	require.NoError(b.t, b.s.GiveSignupGift(context.Background(), user))
}

// grant is the grant credit the account holds. An account without a wallet
// holds none.
func (b giftBench) grant(user int64) int64 {
	b.t.Helper()
	var paid, grant int64
	require.NoError(b.t, b.s.db.QueryRow(`SELECT COALESCE(sum(available_paid),0),COALESCE(sum(available_grant),0) FROM ob_wallets WHERE user_id=$1`, user).Scan(&paid, &grant))
	require.Zero(b.t, paid)
	return grant
}

func (b giftBench) grants() (n int) {
	b.t.Helper()
	require.NoError(b.t, b.s.db.QueryRow("SELECT count(*) FROM ob_trial_grants").Scan(&n))
	return n
}

// Nothing has been saved yet: the campaign reads as off and gives nothing.
func TestSignupGiftIsOffUntilSwitchedOn(t *testing.T) {
	b := newGiftBench(t)
	gift, err := b.s.SignupGift(context.Background())
	require.NoError(t, err)
	require.Equal(t, SignupGift{Units: giftText, Today: GiftCount{Units: "0"}, Total: GiftCount{Units: "0"}}, gift)
	b.give(1)
	require.Zero(t, b.grant(1))
	require.Zero(t, b.grants())
}

// An account created after the campaign started is credited once, on its
// first request. One created before gets nothing.
func TestSignupGiftCreditsAccountsCreatedAfterItStarts(t *testing.T) {
	b := newGiftBench(t)
	started := b.start(nil)
	require.True(t, started.Enabled)
	require.Nil(t, started.DailyBudget)
	require.NotNil(t, started.Since)
	b.signUp(1, -1)
	b.signUp(2, 0)
	b.signUp(3, 60)

	for range 2 {
		for _, user := range []int64{1, 2, 3} {
			b.give(user)
		}
	}
	require.Zero(t, b.grant(1))
	require.Equal(t, SignupGiftUnits, b.grant(2))
	require.Equal(t, SignupGiftUnits, b.grant(3))

	var kind, operation, campaign string
	require.NoError(t, b.s.db.QueryRow(`SELECT e.kind,e.operation_id,g.campaign_id FROM ob_wallet_entries e JOIN ob_trial_grants g ON e.operation_id='trial/'||g.id::text
      WHERE e.user_id=2 AND e.available_grant_delta=$1`, SignupGiftUnits).Scan(&kind, &operation, &campaign))
	require.Equal(t, "trial", kind)
	require.Equal(t, signupCampaign, campaign)

	gift, err := b.s.SignupGift(context.Background())
	require.NoError(t, err)
	two := GiftCount{Accounts: 2, Units: strconv.FormatInt(2*SignupGiftUnits, 10)}
	require.Equal(t, two, gift.Today)
	require.Equal(t, two, gift.Total)

	// The account has nothing to claim, and cannot claim the campaign by name.
	open, err := b.s.TrialAvailable(context.Background(), 1)
	require.NoError(t, err)
	require.False(t, open)
	_, err = b.s.GrantTrial(context.Background(), 1, signupCampaign, uuid.NewString())
	requireFault(t, err, 403, "trial_ineligible")
}

// The console loads several pages of a new account at once. Each request
// checks, and the account is credited once.
func TestSignupGiftIsCreditedOnceToConcurrentRequests(t *testing.T) {
	b := newGiftBench(t)
	b.start(nil)
	b.signUp(2, 0)
	var wg sync.WaitGroup
	errs := make([]error, 12)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = b.s.GiveSignupGift(context.Background(), 2)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, SignupGiftUnits, b.grant(2))
	require.Equal(t, 1, b.grants())
}

// A daily budget covers that many gifts a day. An account passed over is
// credited once there is budget again.
func TestSignupGiftStaysWithinTheDailyBudget(t *testing.T) {
	b := newGiftBench(t)
	started := b.start(units(5))
	require.Equal(t, units(5), started.DailyBudget)
	b.signUp(2, 0)
	b.signUp(3, 0)
	var wg sync.WaitGroup
	for _, user := range []int64{2, 3} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.give(user)
		}()
	}
	wg.Wait()
	require.Equal(t, 1, b.grants())
	require.Equal(t, SignupGiftUnits, b.grant(2)+b.grant(3))
	b.give(2)
	b.give(3)
	require.Equal(t, 1, b.grants())

	// The budget is counted by the day in UTC+8.
	_, err := b.s.db.Exec("UPDATE ob_trial_grants SET granted_at=date_trunc('day',now(),'Asia/Singapore')-interval '1 second'")
	require.NoError(t, err)
	b.give(2)
	b.give(3)
	require.Equal(t, 2, b.grants())
	require.Equal(t, [2]int64{SignupGiftUnits, SignupGiftUnits}, [2]int64{b.grant(2), b.grant(3)})
	gift, err := b.s.SignupGift(context.Background())
	require.NoError(t, err)
	require.Equal(t, GiftCount{Accounts: 1, Units: giftText}, gift.Today)
	require.Equal(t, int64(2), gift.Total.Accounts)

	// Raising the budget does not restart the campaign, and taking it away
	// lifts the limit.
	raised := b.save(SignupGiftChange{Enabled: on(), DailyBudget: nil, ExpectedEnabled: on(), ExpectedBudget: units(5)})
	require.Equal(t, started.Since, raised.Since)
	b.signUp(4, 1)
	b.give(4)
	require.Equal(t, SignupGiftUnits, b.grant(4))
}

// Switching the campaign off stops the gift. Switching it on again starts it
// anew, and an account that signed up in between stays without.
func TestSignupGiftRestartsWhenSwitchedOnAgain(t *testing.T) {
	b := newGiftBench(t)
	first := b.start(nil)
	b.signUp(2, 0)
	stopped := b.save(SignupGiftChange{Enabled: off(), ExpectedEnabled: on()})
	require.False(t, stopped.Enabled)
	require.Nil(t, stopped.Since)
	b.give(2)
	require.Zero(t, b.grant(2))

	// An hour passes.
	_, err := b.s.db.Exec(`UPDATE ob_trial_campaigns SET starts_at=starts_at-interval '1 hour' WHERE signup;
      UPDATE users SET created_at=created_at-interval '1 hour' WHERE id=2`)
	require.NoError(t, err)
	again := b.save(SignupGiftChange{Enabled: on(), ExpectedEnabled: off()})
	require.True(t, again.Since.After(*first.Since))
	b.signUp(3, 0)
	b.give(2)
	b.give(3)
	require.Zero(t, b.grant(2))
	require.Equal(t, SignupGiftUnits, b.grant(3))
}

// An account that cannot have the gift is passed over without an error: the
// request that checked goes on.
func TestSignupGiftPassesOverAccountsItCannotCredit(t *testing.T) {
	b := newGiftBench(t)
	b.start(nil)
	for user := int64(2); user <= 5; user++ {
		b.signUp(user, 0)
	}
	for _, stmt := range []string{
		"UPDATE users SET balance=3 WHERE id=2",
		"UPDATE users SET status='disabled' WHERE id=3",
		"INSERT INTO user_subscriptions(user_id,status) VALUES (4,'active')",
		"UPDATE users SET balance=3 WHERE id=5",
		"UPDATE users SET balance=0 WHERE id=5",
	} {
		_, err := b.s.db.Exec(stmt)
		require.NoError(t, err, stmt)
	}
	for user := int64(2); user <= 6; user++ {
		b.give(user)
		require.Zero(t, b.grant(user), user)
	}
	require.Zero(t, b.grants())
}

func TestSignupGiftRefusals(t *testing.T) {
	ctx := context.Background()
	b := newGiftBench(t)
	text := func(v string) *string { return &v }
	for name, change := range map[string]SignupGiftChange{
		"no switch":          {ExpectedEnabled: off()},
		"no expected switch": {Enabled: on()},
		"below one gift":     {Enabled: on(), ExpectedEnabled: off(), DailyBudget: units(4)},
		"not whole yuan":     {Enabled: on(), ExpectedEnabled: off(), DailyBudget: text("550000000")},
		"too large":          {Enabled: on(), ExpectedEnabled: off(), DailyBudget: text(strconv.FormatInt(MaxSignupDailyBudget+UnitsPerYuan, 10))},
		"not a number":       {Enabled: on(), ExpectedEnabled: off(), DailyBudget: text("5e8")},
		"padded":             {Enabled: on(), ExpectedEnabled: off(), DailyBudget: text("0500000000")},
		"negative":           {Enabled: on(), ExpectedEnabled: off(), DailyBudget: text("-500000000")},
		"expected malformed": {Enabled: on(), ExpectedEnabled: off(), ExpectedBudget: text("none")},
	} {
		_, err := b.s.SetSignupGift(ctx, change)
		requireFault(t, err, 422, "invalid_signup_gift", name)
	}
	// A refused save leaves nothing behind.
	var campaigns int
	require.NoError(t, b.s.db.QueryRow("SELECT count(*) FROM ob_trial_campaigns").Scan(&campaigns))
	require.Zero(t, campaigns)

	for name, change := range map[string]SignupGiftChange{
		"switch":         {Enabled: on(), ExpectedEnabled: on()},
		"budget":         {Enabled: on(), ExpectedEnabled: off(), ExpectedBudget: units(50)},
		"budget of zero": {Enabled: on(), ExpectedEnabled: off(), ExpectedBudget: text("0")},
	} {
		_, err := b.s.SetSignupGift(ctx, change)
		requireFault(t, err, 409, "signup_gift_changed", name)
	}
	require.NoError(t, b.s.db.QueryRow("SELECT count(*) FROM ob_trial_campaigns").Scan(&campaigns))
	require.Zero(t, campaigns)

	b.start(units(50))
	_, err := b.s.SetSignupGift(ctx, SignupGiftChange{Enabled: off(), ExpectedEnabled: on()})
	requireFault(t, err, 409, "signup_gift_changed")
	largest := text(strconv.FormatInt(MaxSignupDailyBudget, 10))
	saved := b.save(SignupGiftChange{Enabled: on(), DailyBudget: largest, ExpectedEnabled: on(), ExpectedBudget: units(50)})
	require.Equal(t, largest, saved.DailyBudget)
}

// The campaigns an invitation list is written for keep working as they did,
// and one of them may now run without a daily budget.
func TestListedCampaignWithoutABudgetHasNoDailyLimit(t *testing.T) {
	ctx := context.Background()
	b := newGiftBench(t)
	_, err := b.s.db.Exec(`INSERT INTO ob_trial_campaigns VALUES('welcome',true,NULL,now()-interval '1 day',now()+interval '1 day');
      INSERT INTO ob_trial_eligibility VALUES ('welcome',1,'invite-1'),('welcome',2,'invite-2')`)
	require.NoError(t, err)
	b.start(nil)
	b.signUp(1, 0)
	b.give(1)
	for _, user := range []int64{1, 2} {
		open, err := b.s.TrialAvailable(ctx, user)
		require.NoError(t, err)
		require.True(t, open)
		granted, err := b.s.GrantTrial(ctx, user, "welcome", uuid.NewString())
		require.NoError(t, err)
		require.Equal(t, giftText, granted.Units)
	}
	// Account 1 holds the sign-up gift and the listed campaign's grant.
	require.Equal(t, 2*SignupGiftUnits, b.grant(1))
	require.Equal(t, SignupGiftUnits, b.grant(2))
}

// The upgrade leaves the campaigns already there as listed campaigns with the
// budget they had, and allows one sign-up campaign.
func TestSignupGiftMigrationKeepsListedCampaigns(t *testing.T) {
	const migration = "280_onebridge_signup_gift.sql"
	s, err := New(onebridgefixture.DatabaseBefore(t, migration), "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	_, err = s.db.Exec(`INSERT INTO ob_trial_campaigns VALUES('welcome',true,1500000000,now()-interval '1 day',now()+interval '1 day');
      INSERT INTO ob_trial_eligibility VALUES ('welcome',1,'invite-1')`)
	require.NoError(t, err)
	require.NoError(t, onebridgefixture.Apply(s.db, migration))

	var signup bool
	var budget int64
	require.NoError(t, s.db.QueryRow("SELECT signup,daily_budget_units FROM ob_trial_campaigns WHERE id='welcome'").Scan(&signup, &budget))
	require.False(t, signup)
	require.Equal(t, 15*UnitsPerYuan, budget)
	require.NoError(t, s.GiveSignupGift(context.Background(), 1))
	granted, err := s.GrantTrial(context.Background(), 1, "welcome", uuid.NewString())
	require.NoError(t, err)
	require.Equal(t, giftText, granted.Units)

	gift, err := s.SetSignupGift(context.Background(), SignupGiftChange{Enabled: on(), ExpectedEnabled: off()})
	require.NoError(t, err)
	require.True(t, gift.Enabled)
	_, err = s.db.Exec("INSERT INTO ob_trial_campaigns(id,daily_budget_units,starts_at,ends_at,signup) VALUES('second',NULL,now(),'infinity',true)")
	require.ErrorContains(t, err, "ob_trial_signup_campaign")
}
