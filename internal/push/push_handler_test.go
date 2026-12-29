package push

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/openimsdk/open-im-server/v3/internal/push/offlinepush/options"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/rpccache"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	"github.com/openimsdk/protocol/constant"
	pbconv "github.com/openimsdk/protocol/conversation"
	pbgroup "github.com/openimsdk/protocol/group"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/msggateway"
	"github.com/openimsdk/protocol/sdkws"
)

// These tests pin down who gets an online push and who falls back to an offline push.
// Every dependency is an in-memory fake.

type fakeOnlineCache struct {
	rpccache.OnlineCache
	online map[string]bool
	err    error
}

func (f *fakeOnlineCache) GetUsersOnline(_ context.Context, userIDs []string) (online, offline []string, err error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	for _, id := range userIDs {
		if f.online[id] {
			online = append(online, id)
		} else {
			offline = append(offline, id)
		}
	}
	return online, offline, nil
}

// fakeOnlinePusher replaces the gateway call and keeps the real GetOnlinePushFailedUserIDs.
type fakeOnlinePusher struct {
	*DefaultAllNode
	unreachable map[string]bool // looks online, but the gateway cannot deliver
	pushed      []string
	msg         *sdkws.MsgData
}

func (f *fakeOnlinePusher) GetConnsAndOnlinePush(_ context.Context, msg *sdkws.MsgData, userIDs []string) ([]*msggateway.SingleMsgToUserResults, error) {
	f.msg = msg
	f.pushed = append(f.pushed, userIDs...)
	var res []*msggateway.SingleMsgToUserResults
	for _, id := range userIDs {
		res = append(res, &msggateway.SingleMsgToUserResults{UserID: id, OnlinePush: !f.unreachable[id]})
	}
	return res, nil
}

type fakeOfflinePusher struct {
	userIDs []string
	title   string
}

func (f *fakeOfflinePusher) Push(_ context.Context, userIDs []string, title, _ string, _ *options.Opts) error {
	f.userIDs = append(f.userIDs, userIDs...)
	f.title = title
	return nil
}

type fakePushDB struct {
	controller.PushDatabase
	userIDs []string
}

func (f *fakePushDB) MsgToOfflinePushMQ(_ context.Context, _ string, userIDs []string, _ *sdkws.MsgData) error {
	f.userIDs = append(f.userIDs, userIDs...)
	return nil
}

type fakeGroupRPC struct {
	pbgroup.GroupClient
	members []string
}

func (f *fakeGroupRPC) GetGroupMemberUserIDs(context.Context, *pbgroup.GetGroupMemberUserIDsReq, ...grpc.CallOption) (*pbgroup.GetGroupMemberUserIDsResp, error) {
	return &pbgroup.GetGroupMemberUserIDsResp{UserIDs: f.members}, nil
}

type fakeConvRPC struct {
	pbconv.ConversationClient
	muted  map[string]bool
	maxSeq []*pbconv.SetConversationMaxSeqReq
}

func (f *fakeConvRPC) GetConversationOfflinePushUserIDs(_ context.Context, in *pbconv.GetConversationOfflinePushUserIDsReq, _ ...grpc.CallOption) (*pbconv.GetConversationOfflinePushUserIDsResp, error) {
	resp := &pbconv.GetConversationOfflinePushUserIDsResp{}
	for _, id := range in.UserIDs {
		if !f.muted[id] {
			resp.UserIDs = append(resp.UserIDs, id)
		}
	}
	return resp, nil
}

func (f *fakeConvRPC) SetConversationMaxSeq(_ context.Context, in *pbconv.SetConversationMaxSeqReq, _ ...grpc.CallOption) (*pbconv.SetConversationMaxSeqResp, error) {
	f.maxSeq = append(f.maxSeq, in)
	return &pbconv.SetConversationMaxSeqResp{}, nil
}

type fakeMsgRPC struct {
	pbmsg.MsgClient
}

func (fakeMsgRPC) GetConversationMaxSeq(context.Context, *pbmsg.GetConversationMaxSeqReq, ...grpc.CallOption) (*pbmsg.GetConversationMaxSeqResp, error) {
	return &pbmsg.GetConversationMaxSeqResp{MaxSeq: 42}, nil
}

type pushFixture struct {
	h       *ConsumerHandler
	cache   *fakeOnlineCache
	online  *fakeOnlinePusher
	offline *fakeOfflinePusher
	db      *fakePushDB
	conv    *fakeConvRPC
}

func newPushFixture(onlineUsers ...string) *pushFixture {
	f := &pushFixture{
		cache:   &fakeOnlineCache{online: make(map[string]bool)},
		online:  &fakeOnlinePusher{unreachable: make(map[string]bool)},
		offline: &fakeOfflinePusher{},
		db:      &fakePushDB{},
		conv:    &fakeConvRPC{muted: make(map[string]bool)},
	}
	for _, id := range onlineUsers {
		f.cache.online[id] = true
	}
	group := &rpcli.GroupClient{GroupClient: &fakeGroupRPC{members: []string{"alice", "bob", "carol", "dave"}}}
	f.h = &ConsumerHandler{
		offlinePusher:      f.offline,
		onlinePusher:       f.online,
		pushDatabase:       f.db,
		onlineCache:        f.cache,
		groupLocalCache:    rpccache.NewGroupLocalCache(group, &config.LocalCache{}, nil),
		config:             &Config{},
		groupClient:        group,
		msgClient:          &rpcli.MsgClient{MsgClient: fakeMsgRPC{}},
		conversationClient: &rpcli.ConversationClient{ConversationClient: f.conv},
	}
	return f
}

// handle encodes the message the way msgtransfer does, so it also covers the format shared by both services.
func (f *pushFixture) handle(t *testing.T, m *sdkws.MsgData) {
	t.Helper()
	m.SendTime = time.Now().UnixMilli()
	data, err := proto.Marshal(&pbmsg.PushMsgDataToMQ{MsgData: m, ConversationID: "conversation"})
	require.NoError(t, err)
	f.h.HandleMs2PsChat(context.Background(), data)
}

func singleMsg(options map[string]bool) *sdkws.MsgData {
	return &sdkws.MsgData{SendID: "alice", RecvID: "bob", ClientMsgID: "c1", Seq: 7, SessionType: constant.SingleChatType, ContentType: constant.Text, Options: options}
}

func groupMsg(options map[string]bool) *sdkws.MsgData {
	return &sdkws.MsgData{SendID: "alice", GroupID: "g1", ClientMsgID: "c1", Seq: 7, SessionType: constant.ReadGroupChatType, ContentType: constant.Text, Options: options}
}

func TestPushSingle_ReceiverOnline(t *testing.T) {
	f := newPushFixture("alice", "bob")
	f.handle(t, singleMsg(nil))
	require.ElementsMatch(t, []string{"alice", "bob"}, f.online.pushed, "the sender's other devices are synced too")
	require.Equal(t, int64(7), f.online.msg.Seq)
	require.Empty(t, f.offline.userIDs)
}

func TestPushSingle_FallsBackToOfflinePush(t *testing.T) {
	t.Run("receiver offline while the sender is online", func(t *testing.T) {
		f := newPushFixture("alice")
		f.handle(t, singleMsg(nil))
		require.Equal(t, []string{"alice"}, f.online.pushed)
		require.Equal(t, []string{"bob"}, f.offline.userIDs)
		require.NotEmpty(t, f.offline.title)
	})
	t.Run("receiver looks online but cannot be reached", func(t *testing.T) {
		f := newPushFixture("alice", "bob")
		f.online.unreachable["bob"] = true
		f.handle(t, singleMsg(nil))
		require.Equal(t, []string{"bob"}, f.offline.userIDs)
	})
}

// Every message type needs a title, vendors reject or hide a push without one.
func TestOfflinePush_MentionHasTitle(t *testing.T) {
	m := groupMsg(nil)
	m.ContentType, m.Content = constant.AtText, []byte(`{"text":"hi @bob","atUserList":["bob"]}`)
	want := constant.ContentType2PushContent[constant.AtText]
	require.NotEmpty(t, want)
	for name, get := range map[string]func(*sdkws.MsgData) (string, string, *options.Opts, error){
		"push": (&ConsumerHandler{}).getOfflinePushInfos, "offline push": (&OfflinePushConsumerHandler{}).getOfflinePushInfos,
	} {
		title, content, _, err := get(m)
		require.NoError(t, err)
		require.Equal(t, want, title, name)
		require.Equal(t, want, content, name)
	}
}

func TestPushSingle_RespectsOptions(t *testing.T) {
	f := newPushFixture("alice")
	f.handle(t, singleMsg(map[string]bool{constant.IsOfflinePush: false}))
	require.Empty(t, f.offline.userIDs, "offline push is switched off")

	f = newPushFixture("alice", "bob")
	f.handle(t, singleMsg(map[string]bool{constant.IsSenderSync: false}))
	require.Equal(t, []string{"bob"}, f.online.pushed, "sender sync is switched off")
}

func TestPushSingle_ToSelfIsPushedOnce(t *testing.T) {
	f := newPushFixture("alice")
	m := singleMsg(nil)
	m.RecvID = "alice"
	f.handle(t, m)
	require.Equal(t, []string{"alice"}, f.online.pushed)
}

func TestPushGroup_OnlyUnreachedMembersGetOfflinePush(t *testing.T) {
	f := newPushFixture("bob") // alice is the sender, carol and dave are offline
	f.conv.muted["dave"] = true
	f.handle(t, groupMsg(nil))
	require.Equal(t, []string{"bob"}, f.online.pushed)
	require.Equal(t, []string{"carol"}, f.db.userIDs, "neither the sender nor muted members")

	f = newPushFixture("bob")
	f.handle(t, groupMsg(map[string]bool{constant.IsOfflinePush: false}))
	require.Empty(t, f.db.userIDs)
}

func TestPushGroup_KickedMemberIsStillNotified(t *testing.T) {
	detail, err := json.Marshal(&sdkws.MemberKickedTips{KickedUserList: []*sdkws.GroupMemberFullInfo{{UserID: "erin"}}})
	require.NoError(t, err)
	content, err := json.Marshal(&sdkws.NotificationElem{Detail: string(detail)})
	require.NoError(t, err)

	f := newPushFixture("bob", "erin") // erin is no longer in the member list
	m := groupMsg(map[string]bool{constant.IsOfflinePush: false})
	m.ContentType, m.Content = constant.MemberKickedNotification, content
	f.handle(t, m)

	require.ElementsMatch(t, []string{"bob", "erin"}, f.online.pushed)
	require.Len(t, f.conv.maxSeq, 1, "erin must not see messages sent after the kick")
	require.Equal(t, []string{"erin"}, f.conv.maxSeq[0].OwnerUserID)
	require.Equal(t, "sg_g1", f.conv.maxSeq[0].ConversationID)
	require.Equal(t, int64(42), f.conv.maxSeq[0].MaxSeq)
}

func TestPush_BrokenDataDoesNotPanic(t *testing.T) {
	f := newPushFixture("bob")
	require.NotPanics(t, func() { f.h.HandleMs2PsChat(context.Background(), []byte("broken")) })
	require.Empty(t, f.online.pushed)
}
