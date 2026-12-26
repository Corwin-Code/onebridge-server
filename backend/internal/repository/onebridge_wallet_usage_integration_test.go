//go:build integration

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The wallet tests run in a database of their own on the suite's PostgreSQL.
// A wallet holds its user row with ON DELETE RESTRICT and the ledger refuses
// every delete, so an account these tests left in the shared database could
// never be removed again, and the suites that start by emptying the users
// table would find it there.
var walletUsage struct {
	once   sync.Once
	db     *sql.DB
	client *dbent.Client
	err    error
}

func openWalletUsageDatabase() (*sql.DB, error) {
	name := "obwalletusage_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := integrationDB.Exec("CREATE DATABASE " + name); err != nil {
		return nil, err
	}
	dsn, err := url.Parse(integrationDSN)
	if err != nil {
		return nil, err
	}
	dsn.Path = "/" + name
	db, err := sql.Open("postgres", dsn.String())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := ApplyMigrations(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func walletUsageDB(t *testing.T) *sql.DB {
	t.Helper()
	walletUsage.once.Do(func() {
		walletUsage.db, walletUsage.err = openWalletUsageDatabase()
		if walletUsage.err == nil {
			walletUsage.client = dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, walletUsage.db)))
		}
	})
	require.NoError(t, walletUsage.err, "open the wallet test database")
	return walletUsage.db
}

func walletUsageClient(t *testing.T) *dbent.Client {
	t.Helper()
	walletUsageDB(t)
	return walletUsage.client
}

// walletUsageFixture is an account that pays for native gateway usage from its
// OneBridge wallet. The key is created before the wallet, as a device key is in
// production only through the managed-key path that has its own test below.
type walletUsageFixture struct {
	userID, keyID, accountID int64
}

func newWalletUsageFixture(t *testing.T, paidUnits, grantUnits int64) walletUsageFixture {
	t.Helper()
	client := walletUsageClient(t)
	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("ob-wallet-usage-%s@example.com", uuid.NewString()),
		PasswordHash: "hash",
	})
	key := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-ob-wallet-" + uuid.NewString(),
		Name:   "device",
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "ob-wallet-usage-" + uuid.NewString(),
		Type: service.AccountTypeAPIKey,
	})
	_, err := walletUsageDB(t).Exec(`INSERT INTO ob_wallets (user_id) VALUES ($1)`, user.ID)
	require.NoError(t, err)
	_, err = walletUsageDB(t).Exec(`INSERT INTO ob_wallet_entries (user_id, operation_id, kind, available_paid_delta, available_grant_delta)
		VALUES ($1, 'fixture', 'topup', $2, $3)`, user.ID, paidUnits, grantUnits)
	require.NoError(t, err)
	return walletUsageFixture{userID: user.ID, keyID: key.ID, accountID: account.ID}
}

func (f walletUsageFixture) command(requestID string, cost float64) *service.UsageBillingCommand {
	return &service.UsageBillingCommand{
		RequestID:   requestID,
		APIKeyID:    f.keyID,
		UserID:      f.userID,
		AccountID:   f.accountID,
		AccountType: service.AccountTypeAPIKey,
		BalanceCost: cost,
	}
}

type walletUsageState struct {
	paid, grant, heldPaid, heldGrant int64
	usageEntries                     int
	usagePaid, usageGrant            int64
	legacyBalance                    string
}

func (f walletUsageFixture) state(t *testing.T) walletUsageState {
	t.Helper()
	var s walletUsageState
	require.NoError(t, walletUsageDB(t).QueryRow(`SELECT available_paid, available_grant, held_paid, held_grant FROM ob_wallets WHERE user_id = $1`, f.userID).
		Scan(&s.paid, &s.grant, &s.heldPaid, &s.heldGrant))
	require.NoError(t, walletUsageDB(t).QueryRow(`SELECT count(*), coalesce(sum(available_paid_delta), 0), coalesce(sum(available_grant_delta), 0)
		FROM ob_wallet_entries WHERE user_id = $1 AND kind = 'usage'`, f.userID).Scan(&s.usageEntries, &s.usagePaid, &s.usageGrant))
	require.NoError(t, walletUsageDB(t).QueryRow(`SELECT balance::text FROM users WHERE id = $1`, f.userID).Scan(&s.legacyBalance))
	return s
}

func requireSQLState(t *testing.T, err error, code string) {
	t.Helper()
	var pqErr *pq.Error
	require.Truef(t, errors.As(err, &pqErr), "want SQLSTATE %s, got %v", code, err)
	require.Equal(t, code, string(pqErr.Code), pqErr.Message)
}

// The grant is spent before the paid balance, and a request that costs more
// than what is left is still charged in full: the shortfall becomes a negative
// paid balance. users.balance is never touched for a wallet account.
func TestOneBridgeWalletUsage_GrantFirstThenPaidThenDebt(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageBillingRepository(walletUsageClient(t), walletUsageDB(t))
	f := newWalletUsageFixture(t, 200_000_000, 50_000_000) // ¥2.00 paid, ¥0.50 grant

	steps := []struct {
		cost        float64
		paid, grant int64
		balance     float64
		overdrafted bool
	}{
		{0.3, 200_000_000, 20_000_000, 2.2, false},        // inside the grant
		{0.5, 170_000_000, 0, 1.7, false},                 // empties the grant, rest from paid
		{0.00000001, 169_999_999, 0, 1.69999999, false},   // one unit
		{2, -30_000_001, 0, -0.30000001, true},            // more than is left
		{0.1, -40_000_001, 0, -0.40000001, true},          // already in debt
		{1.23456789, -163_456_790, 0, -1.6345679, true},   // quantized to 8 places: 1.23456789
		{0.000000004, -163_456_790, 0, -1.6345679, false}, // rounds to no charge at all
		{0.000000005, -163_456_791, 0, -1.63456791, true}, // rounds up to one unit
		{12345.678, -1_234_731_256_791, 0, -12347.31256791, true},
	}
	entries := 0
	for i, step := range steps {
		result, err := repo.Apply(ctx, f.command(fmt.Sprintf("debt-%d", i), step.cost))
		require.NoError(t, err, "step %d", i)
		require.True(t, result.Applied, "step %d", i)
		state := f.state(t)
		require.Equal(t, step.paid, state.paid, "paid after step %d", i)
		require.Equal(t, step.grant, state.grant, "grant after step %d", i)
		if service.QuantizeUsageBillingAmount(step.cost) == 0 {
			require.Nil(t, result.NewBalance, "step %d charges nothing", i)
		} else {
			entries++
			require.NotNil(t, result.NewBalance, "step %d", i)
			require.InDelta(t, step.balance, *result.NewBalance, 1e-9, "balance after step %d", i)
			require.Equal(t, step.overdrafted, result.BalanceOverdrafted, "overdraft flag at step %d", i)
		}
		require.Equal(t, entries, state.usageEntries, "entries after step %d", i)
		require.Equal(t, "0.00000000", state.legacyBalance)
		require.Zero(t, state.heldPaid)
		require.Zero(t, state.heldGrant)
	}

	// A top-up fills the debt before anything becomes spendable.
	_, err := walletUsageDB(t).Exec(`INSERT INTO ob_wallet_entries (user_id, operation_id, kind, available_paid_delta) VALUES ($1, 'refill', 'topup', $2)`,
		f.userID, int64(1_234_800_000_000))
	require.NoError(t, err)
	require.Equal(t, int64(68_743_209), f.state(t).paid)
}

// A retried charge is applied once, whether the retry comes as a single
// command or inside a batch.
func TestOneBridgeWalletUsage_Deduplicates(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageBillingRepository(walletUsageClient(t), walletUsageDB(t))
	f := newWalletUsageFixture(t, 100_000_000, 0)

	first, err := repo.Apply(ctx, f.command("dedup", 0.25))
	require.NoError(t, err)
	require.True(t, first.Applied)
	second, err := repo.Apply(ctx, f.command("dedup", 0.25))
	require.NoError(t, err)
	require.False(t, second.Applied)
	batch, ok := repo.(service.UsageBillingBatchRepository)
	require.True(t, ok)
	outcomes, err := batch.ApplyBatch(ctx, []*service.UsageBillingCommand{f.command("dedup", 0.25), f.command("dedup-next", 0.25)})
	require.NoError(t, err)
	require.NoError(t, outcomes[0].Err)
	require.False(t, outcomes[0].Result.Applied)
	require.NoError(t, outcomes[1].Err)
	require.True(t, outcomes[1].Result.Applied)

	state := f.state(t)
	require.Equal(t, 2, state.usageEntries)
	require.Equal(t, int64(50_000_000), state.paid)

	// The ledger refuses a second entry for the same request on its own, so a
	// lost dedup record cannot turn a retry into a second charge.
	_, err = walletUsageDB(t).Exec(`DELETE FROM usage_billing_dedup WHERE api_key_id = $1`, f.keyID)
	require.NoError(t, err)
	_, err = repo.Apply(ctx, f.command("dedup", 0.25))
	requireSQLState(t, err, "23505")
	// Doing it again gives the same answer, so the service does not retry it.
	require.ErrorIs(t, err, service.ErrUsageBillingRejected)
	require.Equal(t, state, f.state(t))

	// Nor an amount the ledger cannot hold: it is refused before anything is written.
	_, err = repo.Apply(ctx, f.command("not-an-amount", 1e12))
	require.ErrorIs(t, err, service.ErrUsageBillingRejected)
	require.Equal(t, state, f.state(t))
}

// A batch leaves the wallet, the ledger and each command's result exactly as
// the same commands applied one at a time would.
func TestOneBridgeWalletUsage_BatchMatchesSequential(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageBillingRepository(walletUsageClient(t), walletUsageDB(t))
	batch, ok := repo.(service.UsageBillingBatchRepository)
	require.True(t, ok)
	costs := []float64{0.2, 0.45, 0, 0.6, 0.00000003, 1.5, 0.05}

	sequential := newWalletUsageFixture(t, 100_000_000, 60_000_000)
	batched := newWalletUsageFixture(t, 100_000_000, 60_000_000)
	var want []*service.UsageBillingApplyResult
	for i, cost := range costs {
		result, err := repo.Apply(ctx, sequential.command(fmt.Sprintf("seq-%d", i), cost))
		require.NoError(t, err)
		want = append(want, result)
	}
	cmds := make([]*service.UsageBillingCommand, len(costs))
	for i, cost := range costs {
		cmds[i] = batched.command(fmt.Sprintf("batch-%d", i), cost)
	}
	outcomes, err := batch.ApplyBatch(ctx, cmds)
	require.NoError(t, err)
	require.Len(t, outcomes, len(costs))
	for i := range costs {
		require.NoError(t, outcomes[i].Err, "command %d", i)
		got := outcomes[i].Result
		require.Equal(t, want[i].Applied, got.Applied, "command %d", i)
		require.Equal(t, want[i].BalanceOverdrafted, got.BalanceOverdrafted, "command %d", i)
		require.Equal(t, want[i].NewBalance == nil, got.NewBalance == nil, "command %d", i)
		if want[i].NewBalance != nil {
			require.InDelta(t, *want[i].NewBalance, *got.NewBalance, 1e-9, "command %d", i)
		}
	}
	require.Equal(t, sequential.state(t), batched.state(t))
	state := batched.state(t)
	require.Equal(t, int64(-120_000_003), state.paid)
	require.Zero(t, state.grant)
	require.Equal(t, 6, state.usageEntries)
}

// Concurrent charges on one account each land once, and the split between
// grant and paid adds up no matter how they interleave.
func TestOneBridgeWalletUsage_Concurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	repo := NewUsageBillingRepository(walletUsageClient(t), walletUsageDB(t))
	batch, ok := repo.(service.UsageBillingBatchRepository)
	require.True(t, ok)
	f := newWalletUsageFixture(t, 100_000_000, 30_000_000)

	const workers, each = 24, 7_000_000 // ¥0.07 a request, ¥1.68 in all
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := f.command(fmt.Sprintf("concurrent-%d", i), 0.07)
			if i%3 == 0 {
				outcomes, err := batch.ApplyBatch(ctx, []*service.UsageBillingCommand{cmd})
				if err == nil {
					err = outcomes[0].Err
				}
				errs <- err
				return
			}
			_, err := repo.Apply(ctx, cmd)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	state := f.state(t)
	require.Equal(t, workers, state.usageEntries)
	require.Zero(t, state.grant)
	require.Equal(t, int64(100_000_000+30_000_000-workers*each), state.paid)
	require.Equal(t, int64(-30_000_000), state.usageGrant)
	require.Equal(t, int64(-(workers*each - 30_000_000)), state.usagePaid)
}

// Only usage may leave the paid balance in debt. Every other entry keeps the
// floor the column used to enforce, and a usage entry can only take funds.
func TestOneBridgeWalletUsage_LedgerRules(t *testing.T) {
	f := newWalletUsageFixture(t, 100_000_000, 10_000_000)
	insert := func(kind string, paid, grant, heldPaid, heldGrant int64) error {
		_, err := walletUsageDB(t).Exec(`INSERT INTO ob_wallet_entries
			(user_id, operation_id, kind, available_paid_delta, available_grant_delta, held_paid_delta, held_grant_delta)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, f.userID, uuid.NewString(), kind, paid, grant, heldPaid, heldGrant)
		return err
	}

	requireSQLState(t, insert("refund", -100_000_001, 0, 0, 0), "23514")
	requireSQLState(t, insert("adjustment", -200_000_000, 0, 0, 0), "23514")
	requireSQLState(t, insert("usage", 1, 0, 0, 0), "23514")
	requireSQLState(t, insert("usage", 0, 1, 0, 0), "23514")
	requireSQLState(t, insert("usage", -1, 0, 1, 0), "23514")
	requireSQLState(t, insert("usage", 0, -1, 0, 1), "23514")
	requireSQLState(t, insert("usage", 0, -10_000_001, 0, 0), "23514") // the grant has no debt
	require.NoError(t, insert("refund", -100_000_000, 0, 0, 0))
	require.NoError(t, insert("usage", -5, 0, 0, 0))

	// In debt: nothing but usage may take more, and credits are still accepted.
	requireSQLState(t, insert("refund", -1, 0, 0, 0), "23514")
	requireSQLState(t, insert("adjustment", -1, 0, 0, 0), "23514")
	require.NoError(t, insert("adjustment", 0, -10_000_000, 0, 0))
	require.NoError(t, insert("usage", -1, 0, 0, 0))
	require.NoError(t, insert("topup", 3, 0, 0, 0))
	state := f.state(t)
	require.Equal(t, int64(-3), state.paid)
	require.Zero(t, state.grant)
}

// An account with a wallet cannot create a gateway key for itself. OneBridge
// can write the row a device binding needs, and only inside the transaction
// that asks for it.
func TestOneBridgeWalletUsage_ManagedKeyTrigger(t *testing.T) {
	ctx := context.Background()
	f := newWalletUsageFixture(t, 0, 0)
	const insertKey = `INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, $2, 'device', 'disabled') RETURNING id`

	conn, err := walletUsageDB(t).Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	var id int64
	requireSQLState(t, conn.QueryRowContext(ctx, insertKey, f.userID, "sk-"+uuid.NewString()).Scan(&id), "55000")

	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('onebridge.managed_key', 'on', true)`)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRowContext(ctx, insertKey, f.userID, "sk-"+uuid.NewString()).Scan(&id))
	require.NoError(t, tx.Commit())
	require.Positive(t, id)

	// The flag ended with that transaction, on the very same connection.
	requireSQLState(t, conn.QueryRowContext(ctx, insertKey, f.userID, "sk-"+uuid.NewString()).Scan(&id), "55000")

	tx, err = conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('onebridge.managed_key', 'on', true)`)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	requireSQLState(t, conn.QueryRowContext(ctx, insertKey, f.userID, "sk-"+uuid.NewString()).Scan(&id), "55000")

	// Accounts without a wallet are not affected either way.
	other := mustCreateUser(t, walletUsageClient(t), &service.User{Email: fmt.Sprintf("ob-plain-%s@example.com", uuid.NewString()), PasswordHash: "hash"})
	require.NoError(t, conn.QueryRowContext(ctx, insertKey, other.ID, "sk-"+uuid.NewString()).Scan(&id))
}

// An account without a wallet is billed on users.balance as before, and no
// ledger entry is written for it.
func TestOneBridgeWalletUsage_LeavesOtherAccountsAlone(t *testing.T) {
	ctx := context.Background()
	client := walletUsageClient(t)
	repo := NewUsageBillingRepository(client, walletUsageDB(t))
	user := mustCreateUser(t, client, &service.User{Email: fmt.Sprintf("ob-plain-%s@example.com", uuid.NewString()), PasswordHash: "hash", Balance: 3})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-ob-plain-" + uuid.NewString(), Name: "plain"})
	account := mustCreateAccount(t, client, &service.Account{Name: "ob-plain-" + uuid.NewString(), Type: service.AccountTypeAPIKey})
	f := walletUsageFixture{userID: user.ID, keyID: key.ID, accountID: account.ID}

	result, err := repo.Apply(ctx, f.command("plain", 1.25))
	require.NoError(t, err)
	require.InDelta(t, 1.75, *result.NewBalance, 1e-9)
	batch, ok := repo.(service.UsageBillingBatchRepository)
	require.True(t, ok)
	outcomes, err := batch.ApplyBatch(ctx, []*service.UsageBillingCommand{f.command("plain-batch", 0.5)})
	require.NoError(t, err)
	require.InDelta(t, 1.25, *outcomes[0].Result.NewBalance, 1e-9)

	var balance string
	var entries int
	require.NoError(t, walletUsageDB(t).QueryRow(`SELECT balance::text FROM users WHERE id = $1`, user.ID).Scan(&balance))
	require.Equal(t, "1.25000000", balance)
	err = walletUsageDB(t).QueryRow(`SELECT count(*) FROM ob_wallet_entries WHERE user_id = $1`, user.ID).Scan(&entries)
	require.NoError(t, err)
	require.Zero(t, entries)
	require.ErrorIs(t, walletUsageDB(t).QueryRow(`SELECT 1 FROM ob_wallets WHERE user_id = $1`, user.ID).Scan(&entries), sql.ErrNoRows)
}

// The account and operator reports read native usage through ob_native_usage,
// which pairs a charge with the usage record the gateway writes for the same
// request. Both rows come from the real writers here.
func TestOneBridgeWalletUsage_ReportView(t *testing.T) {
	ctx := context.Background()
	client := walletUsageClient(t)
	billing := NewUsageBillingRepository(client, walletUsageDB(t))
	logs := NewUsageLogRepository(client, walletUsageDB(t))
	f := newWalletUsageFixture(t, 100_000_000, 1_000_000) // ¥1.00 paid, ¥0.01 grant

	// The gateway prefixes the request ID with where it came from.
	const requestID = "client:0c5e1f6a-view"
	result, err := billing.Apply(ctx, f.command(requestID, 0.0408))
	require.NoError(t, err)
	require.True(t, result.Applied)
	endpoint, multiplier, firstToken := "/v1/messages", 1.5, 420
	created, err := logs.Create(ctx, &service.UsageLog{
		UserID: f.userID, APIKeyID: f.keyID, AccountID: f.accountID, RequestID: requestID,
		Model: "mapped-model", RequestedModel: "listed-model", InboundEndpoint: &endpoint,
		InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 8000, CacheCreationTokens: 2000,
		InputCost: 0.003, OutputCost: 0.0075, CacheReadCost: 0.0024, CacheCreationCost: 0.0075,
		TotalCost: 0.0204, ActualCost: 0.0408, RateMultiplier: 2, AccountRateMultiplier: &multiplier,
		FirstTokenMs: &firstToken, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.True(t, created)
	// A charge with no usage record is listed with what the ledger alone knows.
	_, err = billing.Apply(ctx, f.command("generated:lost", 2))
	require.NoError(t, err)
	// A prompt served from the cache whole has no uncached input, and so no
	// price to say what the cache saved.
	_, err = billing.Apply(ctx, f.command("client:whole", 0.0048))
	require.NoError(t, err)
	created, err = logs.Create(ctx, &service.UsageLog{
		UserID: f.userID, APIKeyID: f.keyID, AccountID: f.accountID, RequestID: "client:whole",
		Model: "mapped-model", RequestedModel: "listed-model", InboundEndpoint: &endpoint,
		CacheReadTokens: 8000, CacheReadCost: 0.0024, TotalCost: 0.0024, ActualCost: 0.0048,
		RateMultiplier: 2, AccountRateMultiplier: &multiplier, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.True(t, created)

	type row struct {
		request                           string
		tool, model                       sql.NullString
		charged, paid                     int64
		input, output, read, write, first sql.NullInt64
		saved, cost                       sql.NullInt64
	}
	rows, err := walletUsageDB(t).Query(`SELECT request_id, tool, model, charged_units, paid_units, input_tokens, output_tokens,
		cache_read_tokens, cache_creation_tokens, ttft_ms, cache_difference_units, cost_units
		FROM ob_native_usage WHERE user_id = $1 ORDER BY entry_id`, f.userID)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.request, &r.tool, &r.model, &r.charged, &r.paid, &r.input, &r.output, &r.read, &r.write, &r.first, &r.saved, &r.cost))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, 3)

	first := got[0]
	require.Equal(t, requestID, first.request)
	require.Equal(t, "claude_code", first.tool.String) // no binding: the protocol tells
	require.Equal(t, "listed-model", first.model.String)
	require.EqualValues(t, 4_080_000, first.charged)
	require.EqualValues(t, 3_080_000, first.paid) // the grant paid the first ¥0.01
	require.EqualValues(t, 11000, first.input.Int64)
	require.EqualValues(t, 500, first.output.Int64)
	require.EqualValues(t, 8000, first.read.Int64)
	require.EqualValues(t, 2000, first.write.Int64)
	require.EqualValues(t, 420, first.first.Int64)
	require.EqualValues(t, 4_020_000, first.saved.Int64)
	require.EqualValues(t, 3_060_000, first.cost.Int64)

	lost := got[1]
	require.Equal(t, "generated:lost", lost.request)
	require.EqualValues(t, 200_000_000, lost.charged)
	require.EqualValues(t, 200_000_000, lost.paid)
	require.False(t, lost.tool.Valid)
	require.False(t, lost.model.Valid)
	require.False(t, lost.input.Valid)
	require.False(t, lost.saved.Valid)
	require.False(t, lost.cost.Valid)

	// Nothing saved is a figure; only the lost record leaves savings unknown.
	whole := got[2]
	require.Equal(t, "client:whole", whole.request)
	require.EqualValues(t, 480_000, whole.charged)
	require.EqualValues(t, 8000, whole.input.Int64)
	require.EqualValues(t, 8000, whole.read.Int64)
	require.True(t, whole.saved.Valid)
	require.Zero(t, whole.saved.Int64)
	require.EqualValues(t, 360_000, whole.cost.Int64)
}
