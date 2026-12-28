package clientbridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type DeviceBind struct {
	Installation string `json:"installation_id"`
	Tool         string `json:"tool"`
	Label        string `json:"label,omitempty"`
	Rotate       bool   `json:"rotate,omitempty"`
	Expected     string `json:"expected_binding_id,omitempty"`
}
type BoundDevice struct {
	ID     string `json:"binding_id"`
	Tool   string `json:"tool"`
	Key    string `json:"device_api_key"`
	Origin string `json:"gateway_origin"`
}
type Binding struct {
	Created      *time.Time `json:"created_at,omitempty"`
	Prefix       string     `json:"key_prefix,omitempty"`
	ID           string     `json:"binding_id"`
	Installation string     `json:"installation_id"`
	Tool         string     `json:"tool"`
	State        string     `json:"status"`
	Label        string     `json:"label,omitempty"`
	Expires      *time.Time `json:"expires_at,omitempty"`
	LastUsed     *time.Time `json:"last_used_at,omitempty"`
}
type DevicesPage struct {
	Items []Binding `json:"items"`
	Next  string    `json:"next_cursor,omitempty"`
}
type DeviceCheck struct {
	ID     string `json:"binding_id"`
	Method string `json:"method"`
	State  string `json:"state"`
}

func validTool(tool string) bool {
	return tool == "claude_code" || tool == "codex_cli" || tool == "workbuddy"
}
func validUUID(v string) bool {
	u, e := uuid.Parse(v)
	return e == nil && len(v) == 36 && u.String() == strings.ToLower(v)
}
func (s *Store) Bind(ctx context.Context, user int64, op string, in DeviceBind) (result BoundDevice, created bool, err error) {
	if !validTool(in.Tool) {
		return result, false, fault(400, "invalid_binding")
	}
	return s.bind(ctx, user, op, in)
}

// IssueAPIKey creates a console key that can use any of the three metered tool routes.
func (s *Store) IssueAPIKey(ctx context.Context, user int64, op, label string) (BoundDevice, bool, error) {
	label = strings.TrimSpace(label)
	if !validUUID(op) || label == "" {
		return BoundDevice{}, false, fault(400, "invalid_binding")
	}
	return s.bind(ctx, user, op, DeviceBind{Installation: op, Tool: "universal", Label: label})
}

// RotateAPIKey reuses the bind transaction, including its compare-and-swap
// against the exact previous binding. A retry may reference a revoked row.
func (s *Store) RotateAPIKey(ctx context.Context, user int64, op, id string) (BoundDevice, bool, error) {
	if !validUUID(id) {
		return BoundDevice{}, false, fault(404, "not_found")
	}
	in := DeviceBind{Rotate: true, Expected: id}
	err := s.db.QueryRowContext(ctx, "SELECT installation_id,tool,label FROM ob_device_bindings WHERE user_id=$1 AND id=$2", user, id).Scan(&in.Installation, &in.Tool, &in.Label)
	if err != nil {
		return BoundDevice{}, false, queryError(err)
	}
	return s.bind(ctx, user, op, in)
}

func (s *Store) bind(ctx context.Context, user int64, op string, in DeviceBind) (result BoundDevice, created bool, err error) {
	if err = checkIdempotency(op); err != nil {
		return
	}
	if !validUUID(in.Installation) || utf8.RuneCountInString(in.Label) > 80 || in.Rotate != (in.Expected != "") {
		return result, false, fault(400, "invalid_binding")
	}
	in.Installation = strings.ToLower(in.Installation)
	encoded, err := json.Marshal(in)
	if err != nil {
		return result, false, err
	}
	hash := digest(string(encoded))
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if e := lockUser(ctx, tx, user); e != nil {
			return e
		}
		var prior, ciphertext []byte
		var usable bool
		e := tx.QueryRowContext(ctx, `SELECT o.fingerprint,b.id,b.tool,o.sealed_key,
          b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now()) AND o.replay_until>now()
          FROM ob_bind_operations o JOIN ob_device_bindings b ON (b.user_id,b.id)=(o.user_id,o.binding_id)
          WHERE o.user_id=$1 AND o.idempotency_key=$2`, user, op).Scan(&prior, &result.ID, &result.Tool, &ciphertext, &usable)
		if e == nil {
			if !bytes.Equal(prior, hash) {
				return fault(409, "idempotency_conflict")
			}
			if !usable || len(ciphertext) < s.seal.NonceSize() {
				return &Fault{Status: 409, Reason: "binding_changed", BindingID: result.ID}
			}
			n := s.seal.NonceSize()
			data, e := s.seal.Open(nil, ciphertext[:n], ciphertext[n:], []byte(result.ID))
			if e != nil {
				return e
			}
			result.Key = string(data)
			result.Origin = s.origin
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE ob_device_bindings SET state='expired' WHERE user_id=$1 AND installation_id=$2 AND tool=$3
          AND state='active' AND expires_at<=now()`, user, in.Installation, in.Tool)
		if e != nil {
			return e
		}
		var current string
		e = tx.QueryRowContext(ctx, `SELECT id FROM ob_device_bindings WHERE user_id=$1 AND installation_id=$2 AND tool=$3 AND state='active' FOR UPDATE`, user, in.Installation, in.Tool).Scan(&current)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if !in.Rotate && current != "" {
			return &Fault{Status: 409, Reason: "binding_exists", BindingID: current}
		}
		if in.Rotate && in.Expected != current {
			return &Fault{Status: 409, Reason: "binding_changed", BindingID: current}
		}
		if current != "" {
			if _, e = tx.ExecContext(ctx, "UPDATE ob_device_bindings SET state='revoked',revoked_at=now() WHERE id=$1", current); e != nil {
				return e
			}
		}
		raw, e := token()
		if e != nil {
			return e
		}
		id := uuid.NewString()
		_, e = tx.ExecContext(ctx, `INSERT INTO ob_device_bindings(id,user_id,installation_id,tool,label,key_digest,state,expires_at,display_prefix)
          VALUES ($1,$2,$3,$4,$5,$6,'active',NULL,$7)`, id, user, in.Installation, in.Tool, in.Label, digest(raw), raw[:16])
		if e != nil {
			return e
		}
		nonce := make([]byte, s.seal.NonceSize())
		if _, e = rand.Read(nonce); e != nil {
			return e
		}
		sealed := s.seal.Seal(nonce, nonce, []byte(raw), []byte(id))
		_, e = tx.ExecContext(ctx, `INSERT INTO ob_bind_operations(user_id,idempotency_key,fingerprint,binding_id,sealed_key,replay_until)
          VALUES ($1,$2,$3,$4,$5,now()+interval '10 minutes')`, user, op, hash, id, sealed)
		result = BoundDevice{id, in.Tool, raw, s.origin}
		created = true
		return e
	})
	if err != nil {
		return BoundDevice{}, false, err
	}
	return
}

// ForgetReplays drops the sealed key of each bind operation whose replay window
// has closed. The key is kept only so that a retried bind can be answered with
// the key the first attempt issued.
func (s *Store) ForgetReplays(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "UPDATE ob_bind_operations SET sealed_key=NULL WHERE sealed_key IS NOT NULL AND replay_until<=now()")
	return err
}

func (s *Store) Devices(ctx context.Context, user int64, cursor string, limit int, includeWorkBuddy bool) (DevicesPage, error) {
	return s.listDevices(ctx, user, cursor, limit, includeWorkBuddy, false)
}
func (s *Store) ListAPIKeys(ctx context.Context, user int64, cursor string, limit int) (DevicesPage, error) {
	return s.listDevices(ctx, user, cursor, limit, true, true)
}
func (s *Store) listDevices(ctx context.Context, user int64, cursor string, limit int, includeWorkBuddy, includeUniversal bool) (DevicesPage, error) {
	page := DevicesPage{Items: []Binding{}}
	if limit < 1 || limit > 100 || (cursor != "" && !validUUID(cursor)) {
		return page, fault(400, "invalid_pagination")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,installation_id,tool,CASE WHEN state='active' AND expires_at<=now() THEN 'expired' ELSE state END,
      label,expires_at,CASE WHEN $5 THEN greatest(last_used_at,
      (SELECT max(r.created_at) FROM ob_reservations r WHERE r.user_id=b.user_id AND r.binding_id=b.id))
      ELSE last_used_at END,CASE WHEN $5 THEN created_at END,CASE WHEN $5 THEN coalesce(display_prefix,'') ELSE '' END FROM ob_device_bindings b WHERE user_id=$1 AND ($4 OR tool <> 'workbuddy') AND ($5 OR tool <> 'universal') AND (NULLIF($2,'')::uuid IS NULL OR id>NULLIF($2,'')::uuid)
      ORDER BY id LIMIT $3`, user, cursor, limit+1, includeWorkBuddy, includeUniversal)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var b Binding
		if err = rows.Scan(&b.ID, &b.Installation, &b.Tool, &b.State, &b.Label, &b.Expires, &b.LastUsed, &b.Created, &b.Prefix); err != nil {
			return page, err
		}
		if len(page.Items) == limit {
			page.Next = page.Items[limit-1].ID
			break
		}
		page.Items = append(page.Items, b)
	}
	return page, rows.Err()
}
func (s *Store) Revoke(ctx context.Context, user int64, id string) error {
	if !validUUID(id) {
		return fault(404, "not_found")
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, user); err != nil {
			return err
		}
		var found string
		return queryError(tx.QueryRowContext(ctx, `UPDATE ob_device_bindings SET state='revoked',revoked_at=COALESCE(revoked_at,now())
          WHERE user_id=$1 AND id=$2 RETURNING id`, user, id).Scan(&found))
	})
}

type DeviceIdentity struct {
	User     int64
	ID, Tool string
}

func (s *Store) AuthenticateDevice(ctx context.Context, key string) (DeviceIdentity, error) {
	var d DeviceIdentity
	if !strings.HasPrefix(key, "ob_device_") || len(key) != len("ob_device_")+64 {
		return d, fault(403, "invalid_device_key")
	}
	err := s.db.QueryRowContext(ctx, `SELECT b.user_id,b.id,b.tool FROM ob_device_bindings b JOIN users u ON b.user_id=u.id
        WHERE b.key_digest=$1 AND b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now()) AND u.status='active' AND u.deleted_at IS NULL`, digest(key)).Scan(&d.User, &d.ID, &d.Tool)
	if errors.Is(err, sql.ErrNoRows) {
		return d, fault(403, "invalid_device_key")
	}
	return d, err
}
func (s *Store) CheckDevice(ctx context.Context, user int64, id, key string) (*DeviceCheck, error) {
	if key != "" {
		d, e := s.AuthenticateDevice(ctx, key)
		if e != nil {
			return nil, e
		}
		if d.User != user || (id != "" && id != d.ID) {
			return nil, fault(403, "invalid_device_key")
		}
		return &DeviceCheck{d.ID, "presented_key", "active"}, nil
	}
	if id == "" {
		return nil, nil
	}
	if !validUUID(id) {
		return nil, fault(404, "not_found")
	}
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN state='active' AND expires_at<=now() THEN 'expired' ELSE state END
        FROM ob_device_bindings WHERE user_id=$1 AND id=$2`, user, id).Scan(&state)
	if err != nil {
		return nil, queryError(err)
	}
	return &DeviceCheck{id, "binding_lookup", state}, nil
}
