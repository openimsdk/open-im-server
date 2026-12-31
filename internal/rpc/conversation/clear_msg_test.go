package conversation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/notification"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	pbconversation "github.com/openimsdk/protocol/conversation"
	"github.com/openimsdk/protocol/msg"
)

type clearDB struct {
	controller.ConversationDatabase
	conversation *model.Conversation
	update       map[string]any
}

func (d *clearDB) FindRandConversation(context.Context, int64, int) ([]*model.Conversation, error) {
	return []*model.Conversation{d.conversation}, nil
}

func (d *clearDB) UpdateUsersConversationField(_ context.Context, _ []string, _ string, args map[string]any) error {
	d.update = args
	return nil
}

type clearMsgRPC struct {
	msg.MsgClient
	expired int64
	minSeqs []int64
}

func (c *clearMsgRPC) GetLastMessageSeqByTime(context.Context, *msg.GetLastMessageSeqByTimeReq, ...grpc.CallOption) (*msg.GetLastMessageSeqByTimeResp, error) {
	return &msg.GetLastMessageSeqByTimeResp{Seq: c.expired}, nil
}

func (c *clearMsgRPC) SetUserConversationsMinSeq(_ context.Context, in *msg.SetUserConversationsMinSeqReq, _ ...grpc.CallOption) (*msg.SetUserConversationsMinSeqResp, error) {
	c.minSeqs = append(c.minSeqs, in.Seq)
	return &msg.SetUserConversationsMinSeqResp{}, nil
}

// The min seq hides messages the user cleared, or messages from before the user joined. Expired messages may only
// raise it, otherwise the hidden messages become visible again.
func TestClearUserConversationMsg_MinSeqNeverGoesDown(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, tt := range []struct {
		name            string
		minSeq, expired int64
		want            []int64
	}{
		{"nothing hidden yet", 0, 50, []int64{51}},
		{"more expired than hidden", 20, 50, []int64{51}},
		{"more hidden than expired", 101, 50, nil},
		{"nothing expired", 20, 0, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := &clearDB{conversation: &model.Conversation{OwnerUserID: "alice", ConversationID: "sg_g1", MinSeq: tt.minSeq, IsMsgDestruct: true, MsgDestructTime: 7 * 86400}}
			rpc := &clearMsgRPC{expired: tt.expired}
			s := &conversationServer{
				conversationDatabase: db, msgClient: &rpcli.MsgClient{MsgClient: rpc},
				conversationNotificationSender: &ConversationNotificationSender{notification.NewNotificationSender(&config.Notification{}, notification.WithLocalSendMsg(func(context.Context, *msg.SendMsgReq) (*msg.SendMsgResp, error) {
					return &msg.SendMsgResp{}, nil
				}))},
			}
			_, err := s.ClearUserConversationMsg(context.Background(), &pbconversation.ClearUserConversationMsgReq{Timestamp: now, Limit: 1})
			require.NoError(t, err)
			require.Equal(t, tt.want, rpc.minSeqs)
			require.Contains(t, db.update, "latest_msg_destruct_time")
			if tt.want == nil {
				require.NotContains(t, db.update, "min_seq")
			} else {
				require.Equal(t, tt.want[0], db.update["min_seq"])
			}
		})
	}
}
