package clientbridge

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) ChannelForOrder(ctx context.Context, id string) (c PaymentChannel, err error) {
	err = queryError(s.db.QueryRowContext(ctx, "SELECT method,issuer,merchant_ref,instance_id FROM ob_topup_orders WHERE id=$1", id).Scan(&c.Method, &c.Issuer, &c.Merchant, &c.Instance))
	return
}
func (s *Store) KnownChannel(ctx context.Context, method string, instance int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ob_payment_channels WHERE method=$1 AND provider_instance_id=$2)
      OR EXISTS(SELECT 1 FROM ob_topup_orders WHERE method=$1 AND instance_id=$2)`, method, instance).Scan(&ok)
	return ok, err
}
func (s *Store) ClaimQR(ctx context.Context, id string) (bool, error) {
	var got string
	err := s.db.QueryRowContext(ctx, `UPDATE ob_topup_orders SET qr_lease_until=now()+interval '30 seconds'
        WHERE id=$1 AND state='waiting_confirmation' AND expires_at>now() AND qr_payload IS NULL
        AND (qr_lease_until IS NULL OR qr_lease_until<now()) RETURNING id`, id).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
func (s *Store) ClearOldNonces(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM ob_payment_nonces WHERE expires_at<=now()")
	return err
}
