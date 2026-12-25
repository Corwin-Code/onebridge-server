package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// A OneBridge account keeps its money in ob_wallets, and a trigger refuses any
// change to its users.balance. Usage billed by the native gateway is therefore
// written to the wallet ledger. Accounts without a wallet are not affected.

// oneBridgeWalletScale is the number of decimal places in one wallet unit:
// one CNY credit holds 100,000,000 units, the scale usage costs are quantized to.
const oneBridgeWalletScale = 8

// oneBridgeUsageOperation names the ledger entry of one billed request. The
// ledger allows one entry per account and operation, so a charge that reached
// the ledger cannot be written twice even if its dedup record is lost.
func oneBridgeUsageOperation(cmd *service.UsageBillingCommand) string {
	return fmt.Sprintf("usage:%d:%s", cmd.APIKeyID, cmd.RequestID)
}

func oneBridgeUsageUnits(cost float64) (int64, error) {
	units := usageBillingAmount(cost).Shift(oneBridgeWalletScale).Round(0)
	if !units.IsPositive() || !units.BigInt().IsInt64() {
		return 0, fmt.Errorf("%w: onebridge wallet: usage cost %v is not a chargeable amount", service.ErrUsageBillingRejected, cost)
	}
	return units.IntPart(), nil
}

// debitOneBridgeWallet charges the commands at indexes to the wallet of userID,
// in order. It returns false, having changed nothing, when the account has no
// wallet. The grant is spent first. Whatever it cannot cover is taken from the
// paid balance even when that leaves the account in debt: the request has been
// served, and admission is what keeps an account in debt from starting another.
func debitOneBridgeWallet(ctx context.Context, tx *sql.Tx, userID int64, cmds []*service.UsageBillingCommand, indexes []int, report func(index int, balance float64, sufficient bool)) (bool, error) {
	var paid, grant int64
	err := tx.QueryRowContext(ctx, `SELECT available_paid, available_grant FROM ob_wallets WHERE user_id = $1 FOR UPDATE`, userID).Scan(&paid, &grant)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, i := range indexes {
		units, err := oneBridgeUsageUnits(cmds[i].BalanceCost)
		if err != nil {
			return true, err
		}
		fromGrant := min(units, max(grant, 0))
		fromPaid := units - fromGrant
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ob_wallet_entries (user_id, operation_id, kind, available_paid_delta, available_grant_delta)
			VALUES ($1, $2, 'usage', $3, $4)
		`, userID, oneBridgeUsageOperation(cmds[i]), -fromPaid, -fromGrant); err != nil {
			// An integrity violation (the entry is already in the ledger, the
			// account is gone, a check refuses the amounts) repeats on a retry.
			var refused *pq.Error
			if errors.As(err, &refused) && refused.Code.Class() == "23" {
				err = fmt.Errorf("%w: %w", service.ErrUsageBillingRejected, err)
			}
			return true, err
		}
		sufficient := fromPaid <= max(paid, 0)
		paid -= fromPaid
		grant -= fromGrant
		report(i, decimal.New(paid, -oneBridgeWalletScale).Add(decimal.New(grant, -oneBridgeWalletScale)).InexactFloat64(), sufficient)
	}
	return true, nil
}
