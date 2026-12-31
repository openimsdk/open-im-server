package msg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/rpccache"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	"github.com/openimsdk/protocol/constant"
	pbconv "github.com/openimsdk/protocol/conversation"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/tools/errs"
)

// pullDB is a message database whose conversations all end at maxSeq.
type pullDB struct {
	controller.CommonMsgDatabase
	maxSeq    int64
	rangeErr  error
	seqsErr   error
	asked     []int64 // seqs of the last GetMsgBySeqs call
	readSeq   int64
	destructs int64 // time limit of the last GetRandBeforeMsg call
}

func (d *pullDB) GetMaxSeq(context.Context, string) (int64, error) { return d.maxSeq, nil }

func (d *pullDB) GetHasReadSeq(context.Context, string, string) (int64, error) { return d.readSeq, nil }

func (d *pullDB) SetHasReadSeq(_ context.Context, _ string, _ string, seq int64) error {
	d.readSeq = seq
	return nil
}

func (d *pullDB) GetMsgBySeqsRange(context.Context, string, string, int64, int64, int64, int64) (int64, int64, []*sdkws.MsgData, error) {
	if d.rangeErr != nil {
		return 0, 0, nil, d.rangeErr
	}
	return 1, d.maxSeq, []*sdkws.MsgData{{Seq: d.maxSeq}}, nil
}

func (d *pullDB) GetMsgBySeqs(_ context.Context, _ string, _ string, seqs []int64) (int64, int64, []*sdkws.MsgData, error) {
	d.asked = seqs
	if d.seqsErr != nil {
		return 0, 0, nil, d.seqsErr
	}
	return 1, d.maxSeq, []*sdkws.MsgData{{Seq: d.maxSeq}}, nil
}

func (d *pullDB) GetRandBeforeMsg(_ context.Context, ts int64, _ int) ([]*model.MsgDocModel, error) {
	d.destructs = ts
	return nil, nil
}

type pullConvRPC struct {
	pbconv.ConversationClient
	err error
	set []*pbconv.SetConversationsReq
	ctx context.Context
}

func (c *pullConvRPC) GetConversation(_ context.Context, in *pbconv.GetConversationReq, _ ...grpc.CallOption) (*pbconv.GetConversationResp, error) {
	if c.err != nil {
		return nil, c.err
	}
	return &pbconv.GetConversationResp{Conversation: &pbconv.Conversation{
		OwnerUserID: in.OwnerUserID, ConversationID: in.ConversationID, ConversationType: constant.ReadGroupChatType, GroupID: "g1",
	}}, nil
}

func (c *pullConvRPC) SetConversations(ctx context.Context, in *pbconv.SetConversationsReq, _ ...grpc.CallOption) (*pbconv.SetConversationsResp, error) {
	c.ctx = ctx
	c.set = append(c.set, in)
	return &pbconv.SetConversationsResp{}, nil
}

func newPullServer(db *pullDB, conv *pullConvRPC) *msgServer {
	s, _ := newTestServer(&fakeWorld{groupUsers: map[string]*sdkws.GroupMemberFullInfo{"alice": {}, "bob": {}}})
	s.MsgDatabase = db
	s.conversationClient = &rpcli.ConversationClient{ConversationClient: conv}
	s.ConversationLocalCache = rpccache.NewConversationLocalCache(s.conversationClient, &config.LocalCache{}, nil)
	return s
}

func pull(s *msgServer, conversationID string, begin, end int64) (*sdkws.PullMessageBySeqsResp, error) {
	return s.PullMessageBySeqs(as("alice"), &sdkws.PullMessageBySeqsReq{
		UserID:    "alice",
		SeqRanges: []*sdkws.SeqRange{{ConversationID: conversationID, Begin: begin, End: end, Num: 10}},
	})
}

// The client moves its synced seq forward after a successful pull. A failure which is reported as success therefore
// loses the messages of that range for good.
func TestPullMessageBySeqs_FailureIsNotReportedAsSuccess(t *testing.T) {
	down := errors.New("database down")
	for name, tt := range map[string]struct {
		db   *pullDB
		conv *pullConvRPC
		id   string
	}{
		"messages":      {&pullDB{maxSeq: 5, rangeErr: down}, &pullConvRPC{}, "sg_g1"},
		"notifications": {&pullDB{maxSeq: 5, seqsErr: down}, &pullConvRPC{}, "n_g1"},
		"conversation":  {&pullDB{maxSeq: 5}, &pullConvRPC{err: down}, "sg_g1"},
	} {
		_, err := pull(newPullServer(tt.db, tt.conv), tt.id, 1, 5)
		require.ErrorIs(t, err, down, name)
	}
}

// One conversation the user cannot read, or an empty range, must not block the others.
func TestPullMessageBySeqs_SkipsConversationsWithoutReadableMessages(t *testing.T) {
	for name, s := range map[string]*msgServer{
		"no conversation": newPullServer(&pullDB{maxSeq: 5}, &pullConvRPC{err: errs.ErrRecordNotFound.Wrap()}),
		"empty range":     newPullServer(&pullDB{maxSeq: 5, rangeErr: errs.ErrArgs.WrapMsg("seq end < begin")}, &pullConvRPC{}),
	} {
		resp, err := pull(s, "sg_g1", 1, 5)
		require.NoError(t, err, name)
		require.Empty(t, resp.Msgs, name)
	}
}

func TestPullMessageBySeqs_NotificationRangeIsLimitedToExistingSeqs(t *testing.T) {
	db := &pullDB{maxSeq: 3}
	_, err := pull(newPullServer(db, &pullConvRPC{}), "n_g1", -5, 1000)
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2, 3}, db.asked)
}

func TestMarkConversationAsRead_SeqAboveMaxIsRejected(t *testing.T) {
	db := &pullDB{maxSeq: 5}
	_, err := newPullServer(db, &pullConvRPC{}).MarkConversationAsRead(as("alice"), &pbmsg.MarkConversationAsReadReq{
		UserID: "alice", ConversationID: "sg_g1", HasReadSeq: 6,
	})
	require.True(t, errs.ErrArgs.Is(err), "%v", err)
	require.Zero(t, db.readSeq)
}

// The message is already sent when the mention is saved, in the name of the server and not of the sender.
func TestSetConversationAtInfo_SavesMentionsOfOthers(t *testing.T) {
	conv := &pullConvRPC{}
	s := newPullServer(&pullDB{}, conv)
	s.setConversationAtInfo(as("alice"), &sdkws.MsgData{
		SendID: "alice", GroupID: "g1", SessionType: constant.ReadGroupChatType, ContentType: constant.AtText, AtUserIDList: []string{"bob"},
	})
	require.Len(t, conv.set, 1)
	require.Equal(t, []string{"bob"}, conv.set[0].UserIDs)
	require.Equal(t, int32(constant.AtMe), conv.set[0].Conversation.GroupAtType.Value)
	require.NoError(t, authverify.CheckAccess(conv.ctx, "bob"), "the conversation service checks the access to every user")
}

// The request holds an age in seconds, message times are in milliseconds.
func TestDeleteMsgPhysical_UsesMilliseconds(t *testing.T) {
	db := &pullDB{}
	s := newPullServer(db, &pullConvRPC{})
	const week = 7 * 24 * 60 * 60
	_, err := s.DeleteMsgPhysical(authverify.WithTempAdmin(context.Background()), &pbmsg.DeleteMsgPhysicalReq{ConversationIDs: []string{"sg_g1"}, Timestamp: week})
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(-week*time.Second), time.UnixMilli(db.destructs), time.Minute)
}
