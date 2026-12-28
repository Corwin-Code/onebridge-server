//go:build integration

package clientbridge

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalConversations(t *testing.T) {
	db := onebridgefixture.Database(t)
	s := &Store{db: db}
	ctx := context.Background()
	_, e := db.Exec("UPDATE users SET role='admin' WHERE id=3;INSERT INTO ob_console_operator(user_id) VALUES(3);UPDATE users SET email='member@example.test' WHERE id=1")
	require.NoError(t, e)
	for _, id := range []int64{1, 3} {
		ok, e := s.IsConsoleOperator(ctx, id)
		require.NoError(t, e)
		require.Equal(t, id == 3, ok)
	}
	guest := SupportActor{Visitor: strings.Repeat("a0", 32)}
	different := SupportActor{Visitor: strings.Repeat("b1", 32)}
	in := SupportInput{uuid.NewString(), "Setup question"}
	original, e := s.SupportSend(ctx, guest, "", in)
	require.NoError(t, e)
	replay, e := s.SupportSend(ctx, guest, "", in)
	require.NoError(t, e)
	require.Equal(t, original.ID, replay.ID)
	inbox, e := s.SupportInbox(ctx, 0)
	require.NoError(t, e)
	require.Len(t, inbox, 1)
	id := inbox[0].ID
	require.Equal(t, 1, inbox[0].Unread)
	for _, a := range []SupportActor{different, {User: 1}} {
		page, e := s.Conversation(ctx, a, "", 0)
		require.NoError(t, e)
		require.Nil(t, page.Session)
		require.Empty(t, page.Messages)
	}
	_, e = s.SupportSend(ctx, guest, "", SupportInput{uuid.NewString(), "Second question"})
	require.NoError(t, e)
	require.NoError(t, s.SupportMark(ctx, id, original.ID, false))
	inbox, e = s.SupportInbox(ctx, 0)
	require.NoError(t, e)
	require.Equal(t, 1, inbox[0].Unread)
	reply, e := s.SupportSend(ctx, SupportActor{User: 3}, id, SupportInput{uuid.NewString(), "Reply"})
	require.NoError(t, e)
	page, e := s.Conversation(ctx, guest, "", original.ID)
	require.NoError(t, e)
	require.Len(t, page.Messages, 2)
	require.Equal(t, reply.ID, page.Messages[1].ID)
	require.NoError(t, s.SupportMark(ctx, id, reply.ID, false))
	require.NoError(t, s.SupportMark(ctx, id, 0, true))
	page, e = s.Conversation(ctx, guest, "", 0)
	require.NoError(t, e)
	require.Equal(t, "closed", page.Session.Status)
	_, e = s.SupportSend(ctx, SupportActor{User: 1}, "", in)
	require.NoError(t, e)
	page, e = s.Conversation(ctx, SupportActor{User: 1}, "", 0)
	require.NoError(t, e)
	require.Equal(t, "member@example.test", page.Session.Email)
}
