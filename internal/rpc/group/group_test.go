package group

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openimsdk/protocol/constant"
	pbconv "github.com/openimsdk/protocol/conversation"
	pbgroup "github.com/openimsdk/protocol/group"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/protocol/wrapperspb"
	"github.com/openimsdk/tools/mcontext"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
	"github.com/openimsdk/open-im-server/v3/pkg/notification"
	"github.com/openimsdk/open-im-server/v3/pkg/notification/common_user"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
)

type mockGroupDB struct {
	controller.GroupDatabase
}

func (m *mockGroupDB) TakeGroup(ctx context.Context, groupID string) (*model.Group, error) {
	return &model.Group{GroupID: groupID, GroupName: "testGroup"}, nil
}

func (m *mockGroupDB) FindGroupMemberNum(ctx context.Context, groupID string) (uint32, error) {
	return 2, nil
}

func (m *mockGroupDB) TakeGroupOwner(ctx context.Context, groupID string) (*model.GroupMember, error) {
	return &model.GroupMember{GroupID: groupID, UserID: "alice", Nickname: "alice", FaceURL: "http://example.com/face.png"}, nil
}

func (m *mockGroupDB) TakeGroupMember(ctx context.Context, groupID string, userID string) (*model.GroupMember, error) {
	return &model.GroupMember{GroupID: groupID, UserID: userID, Nickname: userID, FaceURL: "http://example.com/face.png", RoleLevel: constant.GroupOwner}, nil
}

func (m *mockGroupDB) UpdateGroup(ctx context.Context, groupID string, data map[string]any) error {
	return nil
}

func (m *mockGroupDB) FindGroupMemberUserID(ctx context.Context, groupID string) ([]string, error) {
	return []string{"alice", "bob"}, nil
}

type mockConversationRpcClient struct {
	pbconv.ConversationClient
	setConversationsFunc func(ctx context.Context, in *pbconv.SetConversationsReq, opts ...grpc.CallOption) (*pbconv.SetConversationsResp, error)
}

func (m *mockConversationRpcClient) SetConversations(ctx context.Context, in *pbconv.SetConversationsReq, opts ...grpc.CallOption) (*pbconv.SetConversationsResp, error) {
	if m.setConversationsFunc != nil {
		return m.setConversationsFunc(ctx, in, opts...)
	}
	return &pbconv.SetConversationsResp{}, nil
}

func TestSetGroupInfoAnnouncement(t *testing.T) {
	for _, method := range []string{"SetGroupInfo", "SetGroupInfoEx"} {
		t.Run(method, func(t *testing.T) {
			ctx := mcontext.WithOpUserIDContext(context.Background(), "alice")
			failure := errors.New("conversation unavailable")
			calls := 0
			client := &mockConversationRpcClient{setConversationsFunc: func(ctx context.Context, in *pbconv.SetConversationsReq, opts ...grpc.CallOption) (*pbconv.SetConversationsResp, error) {
				calls++
				assert.True(t, authverify.IsTempAdmin(ctx))
				assert.Equal(t, "alice", mcontext.GetOpUserID(ctx))
				assert.Equal(t, []string{"alice", "bob"}, in.UserIDs)
				assert.Equal(t, "sg_group", in.Conversation.ConversationID)
				assert.EqualValues(t, constant.GroupNotification, in.Conversation.GroupAtType.Value)
				if calls == 1 {
					return nil, failure
				}
				return &pbconv.SetConversationsResp{}, nil
			}}
			db := &mockGroupDB{}
			sent := make(chan int32, 4)
			sender := &NotificationSender{db: db, getUsersInfo: func(ctx context.Context, ids []string) ([]common_user.CommonUser, error) {
				assert.False(t, authverify.IsTempAdmin(ctx))
				return []common_user.CommonUser{&sdkws.UserInfo{UserID: ids[0]}}, nil
			}, NotificationSender: notification.NewNotificationSender(&config.Notification{}, notification.WithLocalSendMsg(func(ctx context.Context, req *msg.SendMsgReq) (*msg.SendMsgResp, error) {
				sent <- req.MsgData.ContentType
				return &msg.SendMsgResp{}, nil
			}))}
			gs := &groupServer{db: db, notification: sender, conversationClient: &rpcli.ConversationClient{ConversationClient: client}, adminUserIDs: []string{"imAdmin"}, config: &Config{}, webhookClient: webhook.NewWebhookClient("")}
			update := func(name, text string) error {
				if method == "SetGroupInfo" {
					_, err := gs.SetGroupInfo(ctx, &pbgroup.SetGroupInfoReq{GroupInfoForSet: &sdkws.GroupInfoForSet{GroupID: "group", GroupName: name, Notification: text}})
					return err
				}
				req := &pbgroup.SetGroupInfoExReq{GroupID: "group", Notification: &wrapperspb.StringValue{Value: text}}
				if name != "" {
					req.GroupName = &wrapperspb.StringValue{Value: name}
				}
				_, err := gs.SetGroupInfoEx(ctx, req)
				return err
			}
			expect := func(want int32) {
				t.Helper()
				select {
				case got := <-sent:
					assert.Equal(t, want, got)
				case <-time.After(2 * time.Second):
					t.Fatal("notification missing")
				}
			}
			assert.ErrorIs(t, update("new name", "announcement"), failure)
			expect(constant.GroupInfoSetNameNotification)
			assert.NoError(t, update("", "announcement"))
			expect(constant.GroupInfoSetAnnouncementNotification)
			assert.NoError(t, update("", ""))
			if method == "SetGroupInfoEx" {
				expect(constant.GroupInfoSetAnnouncementNotification)
			}
			assert.Equal(t, 2, calls)
		})
	}
}
