package msg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/servererrs"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/msgprocessor"
	"github.com/openimsdk/open-im-server/v3/pkg/rpccache"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	"github.com/openimsdk/protocol/constant"
	pbconv "github.com/openimsdk/protocol/conversation"
	pbgroup "github.com/openimsdk/protocol/group"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/relation"
	"github.com/openimsdk/protocol/sdkws"
	pbuser "github.com/openimsdk/protocol/user"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/mcontext"
)

// These tests pin down who may send a message and what reaches the queue. A success response means
// "accepted by the queue", so nothing may be queued on error and no error may be swallowed.

type queuedMsg struct {
	key string
	msg *sdkws.MsgData
}

type fakeMsgDB struct {
	controller.CommonMsgDatabase
	queued []queuedMsg
	err    error
}

func (f *fakeMsgDB) MsgToMQ(_ context.Context, key string, m *sdkws.MsgData) error {
	if f.err != nil {
		return f.err
	}
	f.queued = append(f.queued, queuedMsg{key: key, msg: proto.Clone(m).(*sdkws.MsgData)})
	return nil
}

// fakeWorld answers the user, relation, conversation and group RPCs.
type fakeWorld struct {
	blackList  map[string]string // owner -> blocked user
	friends    map[string]string // owner -> friend
	globalOpt  int32
	convOpt    *int32 // nil: the receiver has no such conversation yet
	groupInfo  *sdkws.GroupInfo
	groupUsers map[string]*sdkws.GroupMemberFullInfo
}

type fakeUserRPC struct {
	pbuser.UserClient
	w *fakeWorld
}

func (f fakeUserRPC) GetDesignateUsers(_ context.Context, in *pbuser.GetDesignateUsersReq, _ ...grpc.CallOption) (*pbuser.GetDesignateUsersResp, error) {
	resp := &pbuser.GetDesignateUsersResp{}
	for _, id := range in.UserIDs {
		resp.UsersInfo = append(resp.UsersInfo, &sdkws.UserInfo{UserID: id, AppMangerLevel: constant.AppOrdinaryUsers})
	}
	return resp, nil
}

func (f fakeUserRPC) GetGlobalRecvMessageOpt(context.Context, *pbuser.GetGlobalRecvMessageOptReq, ...grpc.CallOption) (*pbuser.GetGlobalRecvMessageOptResp, error) {
	return &pbuser.GetGlobalRecvMessageOptResp{GlobalRecvMsgOpt: f.w.globalOpt}, nil
}

type fakeFriendRPC struct {
	relation.FriendClient
	w *fakeWorld
}

func (f fakeFriendRPC) IsBlack(_ context.Context, in *relation.IsBlackReq, _ ...grpc.CallOption) (*relation.IsBlackResp, error) {
	return &relation.IsBlackResp{
		InUser1Blacks: f.w.blackList[in.UserID1] == in.UserID2,
		InUser2Blacks: f.w.blackList[in.UserID2] == in.UserID1,
	}, nil
}

func (f fakeFriendRPC) IsFriend(_ context.Context, in *relation.IsFriendReq, _ ...grpc.CallOption) (*relation.IsFriendResp, error) {
	return &relation.IsFriendResp{
		InUser1Friends: f.w.friends[in.UserID1] == in.UserID2,
		InUser2Friends: f.w.friends[in.UserID2] == in.UserID1,
	}, nil
}

type fakeConvRPC struct {
	pbconv.ConversationClient
	w *fakeWorld
}

func (f fakeConvRPC) GetConversation(context.Context, *pbconv.GetConversationReq, ...grpc.CallOption) (*pbconv.GetConversationResp, error) {
	if f.w.convOpt == nil {
		return nil, errs.ErrRecordNotFound.Wrap()
	}
	return &pbconv.GetConversationResp{Conversation: &pbconv.Conversation{RecvMsgOpt: *f.w.convOpt}}, nil
}

type fakeGroupRPC struct {
	pbgroup.GroupClient
	w *fakeWorld
}

func (f fakeGroupRPC) GetGroupInfoCache(context.Context, *pbgroup.GetGroupInfoCacheReq, ...grpc.CallOption) (*pbgroup.GetGroupInfoCacheResp, error) {
	return &pbgroup.GetGroupInfoCacheResp{GroupInfo: f.w.groupInfo}, nil
}

func (f fakeGroupRPC) GetGroupMemberUserIDs(context.Context, *pbgroup.GetGroupMemberUserIDsReq, ...grpc.CallOption) (*pbgroup.GetGroupMemberUserIDsResp, error) {
	resp := &pbgroup.GetGroupMemberUserIDsResp{}
	for id := range f.w.groupUsers {
		resp.UserIDs = append(resp.UserIDs, id)
	}
	return resp, nil
}

func (f fakeGroupRPC) GetGroupMemberCache(_ context.Context, in *pbgroup.GetGroupMemberCacheReq, _ ...grpc.CallOption) (*pbgroup.GetGroupMemberCacheResp, error) {
	return &pbgroup.GetGroupMemberCacheResp{Member: f.w.groupUsers[in.GroupMemberID]}, nil
}

func newTestServer(w *fakeWorld) (*msgServer, *fakeMsgDB) {
	db := &fakeMsgDB{}
	noCache := &config.LocalCache{} // without a topic the local caches never touch redis
	return &msgServer{
		MsgDatabase:            db,
		UserLocalCache:         rpccache.NewUserLocalCache(&rpcli.UserClient{UserClient: fakeUserRPC{w: w}}, noCache, nil),
		FriendLocalCache:       rpccache.NewFriendLocalCache(&rpcli.RelationClient{FriendClient: fakeFriendRPC{w: w}}, noCache, nil),
		GroupLocalCache:        rpccache.NewGroupLocalCache(&rpcli.GroupClient{GroupClient: fakeGroupRPC{w: w}}, noCache, nil),
		ConversationLocalCache: rpccache.NewConversationLocalCache(&rpcli.ConversationClient{ConversationClient: fakeConvRPC{w: w}}, noCache, nil),
		config:                 &Config{},
		adminUserIDs:           []string{"imAdmin"},
	}, db
}

func as(userID string) context.Context {
	return mcontext.WithOpUserIDContext(context.Background(), userID)
}

func singleReq(sendID, recvID string) *pbmsg.SendMsgReq {
	return &pbmsg.SendMsgReq{MsgData: &sdkws.MsgData{
		SendID: sendID, RecvID: recvID, ClientMsgID: "client-1",
		SessionType: constant.SingleChatType, ContentType: constant.Text, Content: []byte(`{"content":"hi"}`),
	}}
}

func groupReq(sendID string) *pbmsg.SendMsgReq {
	return &pbmsg.SendMsgReq{MsgData: &sdkws.MsgData{
		SendID: sendID, GroupID: "g1", ClientMsgID: "client-1",
		SessionType: constant.ReadGroupChatType, ContentType: constant.Text, Content: []byte(`{"content":"hi"}`),
	}}
}

func TestSendMsg_SingleChatIsQueued(t *testing.T) {
	s, db := newTestServer(&fakeWorld{})
	resp, err := s.SendMsg(as("alice"), singleReq("alice", "bob"))
	require.NoError(t, err)
	require.Len(t, db.queued, 1)
	got := db.queued[0].msg
	require.NotEmpty(t, resp.ServerMsgID)
	require.Equal(t, got.ServerMsgID, resp.ServerMsgID)
	require.Equal(t, got.SendTime, resp.SendTime)
	require.NotZero(t, resp.SendTime)
	require.Equal(t, "client-1", resp.ClientMsgID)
	require.Equal(t, `{"content":"hi"}`, string(got.Content))
}

// Both directions must share one queue key, the queue only keeps order inside a key.
func TestSendMsg_BothDirectionsShareOneQueueKey(t *testing.T) {
	s, db := newTestServer(&fakeWorld{})
	_, err := s.SendMsg(as("alice"), singleReq("alice", "bob"))
	require.NoError(t, err)
	_, err = s.SendMsg(as("bob"), singleReq("bob", "alice"))
	require.NoError(t, err)
	require.Len(t, db.queued, 2)
	require.Equal(t, db.queued[0].key, db.queued[1].key)
}

func TestSendMsg_QueueFailureIsNotReportedAsSuccess(t *testing.T) {
	w := &fakeWorld{
		groupInfo:  &sdkws.GroupInfo{GroupID: "g1"},
		groupUsers: map[string]*sdkws.GroupMemberFullInfo{"alice": {UserID: "alice", RoleLevel: constant.GroupOrdinaryUsers}},
	}
	s, db := newTestServer(w)
	db.err = errors.New("kafka down")
	for name, req := range map[string]*pbmsg.SendMsgReq{"single": singleReq("alice", "bob"), "group": groupReq("alice")} {
		resp, err := s.SendMsg(as("alice"), req)
		require.ErrorIs(t, err, db.err, name)
		require.Nil(t, resp, name)
	}
}

func TestSendMsg_RejectsInvalidRequests(t *testing.T) {
	s, db := newTestServer(&fakeWorld{})

	_, err := s.SendMsg(as("alice"), &pbmsg.SendMsgReq{})
	require.True(t, errs.ErrArgs.Is(err), "%v", err)

	_, err = s.SendMsg(as("mallory"), singleReq("alice", "bob"))
	require.True(t, servererrs.ErrNoPermission.Is(err), "sending as someone else: %v", err)

	req := singleReq("alice", "bob")
	req.MsgData.SessionType = 99
	_, err = s.SendMsg(as("alice"), req)
	require.True(t, errs.ErrArgs.Is(err), "%v", err)

	require.Empty(t, db.queued)
}

func TestSendMsg_SingleChatRelation(t *testing.T) {
	for _, tt := range []struct {
		name         string
		world        *fakeWorld
		friendVerify bool
		want         errs.CodeError
	}{
		{"receiver blocked the sender", &fakeWorld{blackList: map[string]string{"bob": "alice"}}, false, servererrs.ErrBlockedByPeer},
		{"sender blocked the receiver", &fakeWorld{blackList: map[string]string{"alice": "bob"}}, false, nil},
		{"strangers, friend check off", &fakeWorld{}, false, nil},
		{"strangers, friend check on", &fakeWorld{}, true, servererrs.ErrNotPeersFriend},
		{"receiver has the sender as friend", &fakeWorld{friends: map[string]string{"bob": "alice"}}, true, nil},
		{"only the sender has the receiver as friend", &fakeWorld{friends: map[string]string{"alice": "bob"}}, true, servererrs.ErrNotPeersFriend},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, db := newTestServer(tt.world)
			s.config.RpcConfig.FriendVerify = tt.friendVerify
			_, err := s.SendMsg(as("alice"), singleReq("alice", "bob"))
			if tt.want == nil {
				require.NoError(t, err)
				require.Len(t, db.queued, 1)
				return
			}
			require.True(t, tt.want.Is(err), "%v", err)
			require.Empty(t, db.queued)
		})
	}
}

func TestSendMsg_ReceiveOption(t *testing.T) {
	opt := func(v int32) *int32 { return &v }
	for _, tt := range []struct {
		name        string
		world       *fakeWorld
		queued      bool
		offlinePush bool
	}{
		{"no conversation yet", &fakeWorld{}, true, true},
		{"receive", &fakeWorld{convOpt: opt(constant.ReceiveMessage)}, true, true},
		{"conversation refuses messages", &fakeWorld{convOpt: opt(constant.NotReceiveMessage)}, false, false},
		{"conversation is muted", &fakeWorld{convOpt: opt(constant.ReceiveNotNotifyMessage)}, true, false},
		{"user refuses all messages", &fakeWorld{globalOpt: constant.NotReceiveMessage}, false, false},
		{"user muted all messages", &fakeWorld{globalOpt: constant.ReceiveNotNotifyMessage}, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, db := newTestServer(tt.world)
			_, err := s.SendMsg(as("alice"), singleReq("alice", "bob"))
			if !tt.queued {
				require.Error(t, err)
				require.Empty(t, db.queued)
				return
			}
			require.NoError(t, err)
			require.Len(t, db.queued, 1)
			require.Equal(t, tt.offlinePush, msgprocessor.Options(db.queued[0].msg.Options).IsOfflinePush())
		})
	}
}

func TestSendMsg_GroupPermission(t *testing.T) {
	future := time.Now().Add(time.Hour).UnixMilli()
	past := time.Now().Add(-time.Hour).UnixMilli()
	member := func(role int32, muteEnd int64) *sdkws.GroupMemberFullInfo {
		return &sdkws.GroupMemberFullInfo{UserID: "alice", RoleLevel: role, MuteEndTime: muteEnd}
	}
	for _, tt := range []struct {
		name   string
		status int32
		alice  *sdkws.GroupMemberFullInfo
		want   errs.CodeError
	}{
		{"member", constant.GroupOk, member(constant.GroupOrdinaryUsers, 0), nil},
		{"not a member", constant.GroupOk, nil, servererrs.ErrNotInGroupYet},
		{"dismissed group", constant.GroupStatusDismissed, member(constant.GroupOwner, 0), servererrs.ErrDismissedAlready},
		{"muted member", constant.GroupOk, member(constant.GroupOrdinaryUsers, future), servererrs.ErrMutedInGroup},
		{"mute expired", constant.GroupOk, member(constant.GroupOrdinaryUsers, past), nil},
		{"muted group, member", constant.GroupStatusMuted, member(constant.GroupOrdinaryUsers, 0), servererrs.ErrMutedGroup},
		{"muted group, admin", constant.GroupStatusMuted, member(constant.GroupAdmin, 0), nil},
		{"muted group, owner", constant.GroupStatusMuted, member(constant.GroupOwner, 0), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := &fakeWorld{
				groupInfo:  &sdkws.GroupInfo{GroupID: "g1", Status: tt.status},
				groupUsers: map[string]*sdkws.GroupMemberFullInfo{"bob": {UserID: "bob"}},
			}
			if tt.alice != nil {
				w.groupUsers["alice"] = tt.alice
			}
			s, db := newTestServer(w)
			_, err := s.SendMsg(as("alice"), groupReq("alice"))
			if tt.want == nil {
				require.NoError(t, err)
				require.Len(t, db.queued, 1)
				require.Equal(t, "g1", db.queued[0].key)
				return
			}
			require.True(t, tt.want.Is(err), "%v", err)
			require.Empty(t, db.queued)
		})
	}
}

func TestSendMsg_TypingIsNeverStored(t *testing.T) {
	s, db := newTestServer(&fakeWorld{})
	req := singleReq("alice", "bob")
	req.MsgData.ContentType = constant.Typing
	req.MsgData.Options = map[string]bool{}
	_, err := s.SendMsg(as("alice"), req)
	require.NoError(t, err)
	opts := msgprocessor.Options(db.queued[0].msg.Options)
	require.False(t, opts.IsHistory())
	require.False(t, opts.IsUnreadCount())
	require.False(t, opts.IsOfflinePush())
}
