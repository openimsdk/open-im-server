package msg

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/servererrs"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/protocol/constant"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/mcontext"
)

// streamOfBob holds one stream message that bob sent to alice.
type streamOfBob struct {
	controller.StreamMsgDatabase
	appended int
}

func (s *streamOfBob) GetStreamMsg(context.Context, string, string) (*cache.StreamMsg, error) {
	return &cache.StreamMsg{SendUserID: "bob", RecvID: "alice", SessionType: constant.SingleChatType}, nil
}

func (s *streamOfBob) GetStreamMsgEnd(context.Context, string, string) (bool, error) {
	return false, nil
}

func (s *streamOfBob) AppendStreamMsg(context.Context, string, string, int, []string, bool, bool) (*cache.StreamMsg, error) {
	s.appended++
	return nil, errors.New("stop here")
}

func TestAppendStreamMsg_OnlySenderOrAdmin(t *testing.T) {
	stream := &streamOfBob{}
	s := &msgServer{StreamMsgDatabase: stream}
	req := &pbmsg.AppendStreamMsgReq{ConversationID: "si_alice_bob", ClientMsgID: "c1", Packets: []string{"x"}}
	alice := mcontext.WithOpUserIDContext(context.Background(), "alice")
	bob := mcontext.WithOpUserIDContext(context.Background(), "bob")

	_, err := s.AppendStreamMsg(alice, req)
	require.True(t, servererrs.ErrNoPermission.Is(err), "%v", err)
	require.Zero(t, stream.appended)

	for _, ctx := range []context.Context{bob, authverify.WithTempAdmin(context.Background())} {
		_, err = s.AppendStreamMsg(ctx, req)
		require.EqualError(t, errs.Unwrap(err), "stop here")
	}
	require.Equal(t, 2, stream.appended)
}
