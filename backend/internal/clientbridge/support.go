package clientbridge

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type SupportActor struct {
	User    int64
	Visitor string
	Source  string
}

func (a SupportActor) identity() ([]byte, error) {
	if a.User > 0 {
		return nil, nil
	}
	b, e := hex.DecodeString(a.Visitor)
	if e != nil || len(b) != 32 {
		return nil, fault(401, "visitor_identity_required")
	}
	return digest(a.Visitor), nil
}

type SupportMessage struct {
	ID      int64     `json:"id"`
	Role    string    `json:"sender_role"`
	Content string    `json:"content"`
	Created time.Time `json:"created_at"`
}
type SupportSession struct {
	ID        string    `json:"session_id"`
	Visitor   string    `json:"visitor_label"`
	Email     string    `json:"email,omitempty"`
	Status    string    `json:"status"`
	Unread    int       `json:"unread_admin_count,omitempty"`
	Last      time.Time `json:"last_message_at"`
	Preview   string    `json:"preview,omitempty"`
	Source    string    `json:"source_path,omitempty"`
	Available *string   `json:"available_units,omitempty"`
}
type Conversation struct {
	Session  *SupportSession  `json:"session"`
	Messages []SupportMessage `json:"messages"`
	More     bool             `json:"has_more"`
}
type SupportInput struct {
	Operation string `json:"operation_id"`
	Content   string `json:"content"`
}

const sessionColumns = "s.session_id,s.visitor_label,s.email,s.status,s.unread_admin_count,s.last_message_at"

func (s *Store) IsConsoleOperator(ctx context.Context, user int64) (bool, error) {
	var ok bool
	e := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ob_console_operator o JOIN users u ON u.id=o.user_id WHERE u.id=$1 AND u.status='active' AND u.role='admin' AND u.deleted_at IS NULL)`, user).Scan(&ok)
	return ok, e
}

func (s *Store) Conversation(ctx context.Context, actor SupportActor, adminID string, after int64) (Conversation, error) {
	page := Conversation{Messages: []SupportMessage{}}
	var v SupportSession
	if after < 0 {
		return page, fault(400, "invalid_cursor")
	}
	var row *sql.Row
	if adminID != "" {
		if !validUUID(adminID) {
			return page, fault(400, "invalid_session")
		}
		row = s.db.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM support_sessions s WHERE s.session_id=$1", adminID)
	} else {
		hash, e := actor.identity()
		if e != nil {
			return page, e
		}
		row = s.db.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM support_sessions s WHERE s.user_id=$1 OR s.visitor_digest=$2", actor.User, hash)
	}
	err := row.Scan(&v.ID, &v.Visitor, &v.Email, &v.Status, &v.Unread, &v.Last)
	if errors.Is(err, sql.ErrNoRows) && adminID == "" {
		return page, nil
	}
	if err != nil {
		return page, queryError(err)
	}
	if adminID == "" {
		v.Unread = 0
	}
	page.Session = &v
	rows, e := s.db.QueryContext(ctx, `SELECT id,sender_role,content,created_at FROM support_messages WHERE session_id=$1 AND id>$2 ORDER BY id LIMIT 101`, v.ID, after)
	if e != nil {
		return page, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m SupportMessage
		if e = rows.Scan(&m.ID, &m.Role, &m.Content, &m.Created); e != nil {
			return page, e
		}
		if len(page.Messages) == 100 {
			page.More = true
			break
		}
		page.Messages = append(page.Messages, m)
	}
	return page, rows.Err()
}

func (s *Store) SupportSend(ctx context.Context, actor SupportActor, adminID string, in SupportInput) (SupportMessage, error) {
	var m SupportMessage
	in.Content = strings.TrimSpace(in.Content)
	if !validUUID(in.Operation) || in.Content == "" || utf8.RuneCountInString(in.Content) > 2000 || strings.ContainsRune(in.Content, 0) {
		return m, fault(400, "invalid_message")
	}
	hash, e := actor.identity()
	if adminID != "" {
		if !validUUID(adminID) {
			return m, fault(400, "invalid_session")
		}
	} else if e != nil {
		return m, e
	}
	e = s.transaction(ctx, func(tx *sql.Tx) error {
		id, role := adminID, "user"
		if adminID != "" {
			role = "admin"
			var state string
			if err := tx.QueryRowContext(ctx, "SELECT session_id,status FROM support_sessions WHERE session_id=$1 FOR UPDATE", adminID).Scan(&id, &state); err != nil {
				return queryError(err)
			}
			if state == "closed" {
				// A retry of the same acknowledged request remains idempotent.
				err := tx.QueryRowContext(ctx, `SELECT id,sender_role,content,created_at FROM support_messages
                    WHERE session_id=$1 AND sender_role='admin' AND operation_id=$2`, id, in.Operation).Scan(&m.ID, &m.Role, &m.Content, &m.Created)
				if errors.Is(err, sql.ErrNoRows) {
					return fault(409, "session_closed")
				}
				if err == nil && m.Content != in.Content {
					return fault(409, "message_operation_conflict")
				}
				return err
			}
		} else if actor.User > 0 {
			err := tx.QueryRowContext(ctx, `INSERT INTO support_sessions(session_id,user_id,visitor_label,email)
              SELECT $1,id,'',email FROM users WHERE id=$2 AND status='active' AND deleted_at IS NULL
              ON CONFLICT(user_id) DO UPDATE SET email=excluded.email RETURNING session_id`, uuid.NewString(), actor.User).Scan(&id)
			if err != nil {
				return queryError(err)
			}
		} else {
			key := uuid.NewString()
			err := tx.QueryRowContext(ctx, `INSERT INTO support_sessions(session_id,visitor_digest,visitor_label) VALUES ($1,$2,$3)
              ON CONFLICT(visitor_digest) DO UPDATE SET visitor_label=support_sessions.visitor_label RETURNING session_id`, key, hash, "#"+key[:6]).Scan(&id)
			if err != nil {
				return err
			}
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO support_messages(session_id,sender_role,operation_id,content) VALUES($1,$2,$3,$4)
          ON CONFLICT DO NOTHING RETURNING id,sender_role,content,created_at`, id, role, in.Operation, in.Content).Scan(&m.ID, &m.Role, &m.Content, &m.Created)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `SELECT id,sender_role,content,created_at FROM support_messages WHERE session_id=$1 AND sender_role=$2 AND operation_id=$3`, id, role, in.Operation).Scan(&m.ID, &m.Role, &m.Content, &m.Created)
			if err == nil && m.Content != in.Content {
				return fault(409, "message_operation_conflict")
			}
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE support_sessions SET status='open', last_message_at=clock_timestamp(),
          source_path=CASE WHEN $2='user' AND $3::text IN ('/','/pricing','/guide','/downloads','/privacy','/terms','console') THEN $3 ELSE source_path END,
          unread_admin_count=unread_admin_count+CASE WHEN $2='user' THEN 1 ELSE 0 END WHERE session_id=$1`, id, role, actor.Source)
		return err
	})
	return m, e
}
func (s *Store) SupportInbox(ctx context.Context, offset int) ([]SupportSession, error) {
	if offset < 0 {
		return nil, fault(400, "invalid_cursor")
	}
	rows, e := s.db.QueryContext(ctx, "SELECT "+sessionColumns+`,COALESCE((SELECT left(content,100) FROM support_messages WHERE session_id=s.session_id ORDER BY id DESC LIMIT 1),'')
      ,s.source_path,(coalesce(w.available_paid,0)::numeric+coalesce(w.available_grant,0))::text
      FROM support_sessions s LEFT JOIN ob_wallets w ON w.user_id=s.user_id ORDER BY s.last_message_at DESC,s.session_id LIMIT 100 OFFSET $1`, offset)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	list := []SupportSession{}
	for rows.Next() {
		var v SupportSession
		if e = rows.Scan(&v.ID, &v.Visitor, &v.Email, &v.Status, &v.Unread, &v.Last, &v.Preview, &v.Source, &v.Available); e != nil {
			return nil, e
		}
		if v.Email == "" {
			v.Available = nil
		}
		list = append(list, v)
	}
	return list, rows.Err()
}
func (s *Store) SupportReopen(ctx context.Context, id string) error {
	if !validUUID(id) {
		return fault(400, "invalid_session")
	}
	return queryError(s.db.QueryRowContext(ctx, "UPDATE support_sessions SET status='open' WHERE session_id=$1 RETURNING session_id", id).Scan(&id))
}

func (s *Store) SupportMark(ctx context.Context, id string, through int64, closeSession bool) error {
	if !validUUID(id) || through < 0 {
		return fault(400, "invalid_session")
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var old int64
		if e := tx.QueryRowContext(ctx, "SELECT admin_read_through FROM support_sessions WHERE session_id=$1 FOR UPDATE", id).Scan(&old); e != nil {
			return queryError(e)
		}
		if closeSession {
			_, e := tx.ExecContext(ctx, "UPDATE support_sessions SET status='closed' WHERE session_id=$1", id)
			return e
		}
		_, e := tx.ExecContext(ctx, `WITH mark AS (SELECT greatest($3,coalesce(max(id),0)) AS n FROM support_messages WHERE session_id=$1 AND id<=$2)
          UPDATE support_sessions SET admin_read_through=mark.n,unread_admin_count=(SELECT count(*) FROM support_messages WHERE session_id=$1 AND sender_role='user' AND id>mark.n) FROM mark WHERE session_id=$1`, id, through, old)
		return e
	})
}
