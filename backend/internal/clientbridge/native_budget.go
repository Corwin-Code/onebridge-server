package clientbridge

import "fmt"

// A request the balance does not allow is refused with the reason
// insufficient_budget. The tools show the message of a refusal as it comes, so
// it says in the language of the accounts what the balance is, what the request
// needed, and what would let it start. Amounts are in yuan, to the fen.

const unitsPerFen = UnitsPerYuan / 100

// fenDown is the whole fen in an amount of wallet units, rounded down. A debt
// rounds to the larger debt.
func fenDown(units int64) int64 {
	fen := units / unitsPerFen
	if units%unitsPerFen < 0 {
		fen--
	}
	return fen
}

// fenUp is the same amount rounded up. A cost is stated rounded up and a
// balance rounded down, so the message never makes the request look cheaper,
// or the account richer, than it is.
func fenUp(units int64) int64 { return -fenDown(-units) }

func yuan(fen int64) string { return fmt.Sprintf("¥%d.%02d", fen/100, fen%100) }

// belowMinimum refuses a request of an account whose balance, paid and grant
// together, is under the least a request may start with.
func belowMinimum(balance, minimum int64) *Fault {
	detail := fmt.Sprintf("余额不足：当前余额 %s，低于开始请求所需的最低余额 %s，请充值后重试。", yuan(fenDown(balance)), yuan(fenUp(minimum)))
	if balance < 0 {
		detail = fmt.Sprintf("余额不足：当前欠费 %s，开始请求需要余额不低于 %s，请充值后重试。", yuan(-fenDown(balance)), yuan(fenUp(minimum)))
	}
	return &Fault{Status: 402, Reason: "insufficient_budget", Detail: detail}
}

// OverWorstCase refuses a request of an account that has never paid: the most
// the request can cost is more than its balance.
//
// standard is the most the same request can cost at the standard price. It is
// given for a request that asked for a dearer price level, and is zero when
// there is nothing to say of it. The message names it only when it is the
// lower of the two.
func OverWorstCase(ceiling, balance, standard int64) *Fault {
	// The estimate is a float and the balance whole units. Kept apart, the two
	// cannot be stated as the same amount.
	if ceiling <= balance {
		ceiling = balance + 1
	}
	detail := fmt.Sprintf("余额不足，无法开始这笔请求：按最高花费估算约 %s，当前余额 %s。尚未充值的账号，余额须够付单笔请求的最高花费；充值到账后不再有此限制。",
		yuan(fenUp(ceiling)), yuan(fenDown(balance)))
	if standard > 0 && fenUp(standard) < fenUp(ceiling) {
		detail += fmt.Sprintf("关闭快速模式（优先档）后，这笔请求的最高花费约 %s。", yuan(fenUp(standard)))
	}
	detail += "也可以换用单价更低的模型，或缩短上下文后重试。"
	return &Fault{Status: 402, Reason: "insufficient_budget", Detail: detail}
}
