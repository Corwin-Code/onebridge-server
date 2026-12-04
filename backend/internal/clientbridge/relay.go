package clientbridge

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const RelayPath = "/internal/v1/payment-events"

type RelayKey struct {
	ID, Issuer, Merchant string
	Secret               []byte
	AllowRefund          bool
}

var relayLabel = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func VerifyRelay(now time.Time, k RelayKey, timestamp, nonce, sig string, raw []byte) (ev PaymentEvent, err error) {
	refuse := fault(403, "invalid_relay")
	sec, e := strconv.ParseInt(timestamp, 10, 64)
	if e != nil || strconv.FormatInt(sec, 10) != timestamp || sec < now.Unix()-300 || sec > now.Unix()+300 || len(k.Secret) < 32 || !relayLabel.MatchString(k.ID) || !relayLabel.MatchString(nonce) || len(nonce) < 16 {
		return ev, refuse
	}
	supplied, e := hex.DecodeString(sig)
	if e != nil || len(supplied) != 32 || strings.ToLower(sig) != sig {
		return ev, refuse
	}
	body := sha256.Sum256(raw)
	mac := hmac.New(sha256.New, k.Secret)
	if _, e := mac.Write([]byte(strings.Join([]string{"OB1", "POST", RelayPath, k.ID, timestamp, nonce, hex.EncodeToString(body[:])}, "\n"))); e != nil {
		return ev, refuse
	}
	if !hmac.Equal(supplied, mac.Sum(nil)) {
		return ev, refuse
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&ev) != nil || d.Decode(new(any)) != io.EOF || !ev.valid() || ev.Issuer != k.Issuer || ev.Merchant != k.Merchant || (!k.AllowRefund && ev.Kind == "refund.succeeded") {
		return ev, refuse
	}
	return ev, nil
}
func (s *Store) Relay(ctx context.Context, k RelayKey, timestamp, nonce, sig string, raw []byte) error {
	event, e := VerifyRelay(time.Now(), k, timestamp, nonce, sig, raw)
	if e != nil {
		return e
	}
	// A delivery retry uses a fresh nonce and preserves the event ID.
	r, e := s.db.ExecContext(ctx, `INSERT INTO ob_payment_nonces(key_id,nonce,expires_at) VALUES($1,$2,now()+interval '10 minutes')
      ON CONFLICT(key_id,nonce) DO UPDATE SET expires_at=excluded.expires_at WHERE ob_payment_nonces.expires_at<=now()`, k.ID, nonce)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return fault(403, "relay_nonce_reused")
	}
	return s.ReceivePayment(ctx, event)
}
