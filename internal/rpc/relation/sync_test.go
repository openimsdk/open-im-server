package relation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/notification"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/relation"
	"github.com/openimsdk/tools/mq/memamq"
)

// oneSidedDB: alice deleted bob, but bob still has alice as friend. alice has carol, who deleted alice.
type oneSidedDB struct {
	controller.FriendDatabase
	versions chan string
}

func (oneSidedDB) FindFriendUserIDs(context.Context, string) ([]string, error) {
	return []string{"carol"}, nil
}

func (oneSidedDB) FindFriendUserID(context.Context, string) ([]string, error) {
	return []string{"bob"}, nil
}

func (d oneSidedDB) OwnerIncrVersion(_ context.Context, ownerUserID string, _ []string, _ int32) error {
	d.versions <- ownerUserID
	return nil
}

// A changed profile shows up in the friend lists which contain the user, not in the list of the user.
func TestNotificationUserInfoUpdate_TellsUsersWhoHaveTheFriend(t *testing.T) {
	db := oneSidedDB{versions: make(chan string, 4)}
	notified := make(chan string, 4)
	s := &friendServer{db: db, queue: memamq.NewMemoryQueue(1, 4), notificationSender: &FriendNotificationSender{
		NotificationSender: notification.NewNotificationSender(&config.Notification{}, notification.WithLocalSendMsg(func(_ context.Context, req *msg.SendMsgReq) (*msg.SendMsgResp, error) {
			notified <- req.MsgData.RecvID
			return &msg.SendMsgResp{}, nil
		})),
	}}
	_, err := s.NotificationUserInfoUpdate(context.Background(), &relation.NotificationUserInfoUpdateReq{UserID: "alice"})
	require.NoError(t, err)
	for name, ch := range map[string]chan string{"version": db.versions, "notification": notified} {
		select {
		case got := <-ch:
			require.Equal(t, "bob", got, name)
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", name)
		}
	}
}
