package relation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/notification"
	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/relation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeFriendDatabase struct {
	controller.FriendDatabase
	friendIDs        []string
	versionErrs      map[string]error
	owners           []string
	friendIDsByOwner [][]string
	states           []int32
}

func (f *fakeFriendDatabase) FindFriendUserIDs(context.Context, string) ([]string, error) {
	return f.friendIDs, nil
}

func (f *fakeFriendDatabase) OwnerIncrVersion(_ context.Context, ownerUserID string, friendUserIDs []string, state int32) error {
	f.owners = append(f.owners, ownerUserID)
	f.friendIDsByOwner = append(f.friendIDsByOwner, append([]string(nil), friendUserIDs...))
	f.states = append(f.states, state)
	return f.versionErrs[ownerUserID]
}

type sentNotification struct {
	recvID      string
	contentType int32
}

func newTestFriendNotificationSender(sent chan<- sentNotification) *FriendNotificationSender {
	return &FriendNotificationSender{
		NotificationSender: notification.NewNotificationSender(
			&config.Notification{},
			notification.WithLocalSendMsg(func(_ context.Context, req *msg.SendMsgReq) (*msg.SendMsgResp, error) {
				sent <- sentNotification{
					recvID:      req.MsgData.RecvID,
					contentType: req.MsgData.ContentType,
				}
				return &msg.SendMsgResp{}, nil
			}),
		),
	}
}

func TestNotificationUserInfoUpdateReturnsVersionError(t *testing.T) {
	versionErr := errors.New("increment version failed")
	db := &fakeFriendDatabase{
		friendIDs:   []string{"friend-1", "friend-2"},
		versionErrs: map[string]error{"friend-1": versionErr},
	}
	sent := make(chan sentNotification, 4)
	s := &friendServer{
		db:                 db,
		notificationSender: newTestFriendNotificationSender(sent),
	}

	resp, err := s.NotificationUserInfoUpdate(context.Background(), &relation.NotificationUserInfoUpdateReq{
		UserID: "owner-1",
	})

	require.ErrorIs(t, err, versionErr)
	assert.Nil(t, resp)
	assert.Equal(t, []string{"friend-1"}, db.owners)
	require.Len(t, db.friendIDsByOwner, 1)
	assert.Equal(t, []string{"owner-1"}, db.friendIDsByOwner[0])
	assert.Equal(t, []int32{model.VersionStateUpdate}, db.states)
	select {
	case got := <-sent:
		t.Fatalf("unexpected notification after version write failure: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestNotificationUserInfoUpdateNotifiesFriendsAfterVersionUpdates(t *testing.T) {
	db := &fakeFriendDatabase{
		friendIDs: []string{"friend-1", "friend-2"},
	}
	sent := make(chan sentNotification, 4)
	s := &friendServer{
		db:                 db,
		notificationSender: newTestFriendNotificationSender(sent),
	}

	resp, err := s.NotificationUserInfoUpdate(context.Background(), &relation.NotificationUserInfoUpdateReq{
		UserID: "owner-1",
	})

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, []string{"friend-1", "friend-2"}, db.owners)
	assert.Equal(t, [][]string{{"owner-1"}, {"owner-1"}}, db.friendIDsByOwner)
	assert.Equal(t, []int32{model.VersionStateUpdate, model.VersionStateUpdate}, db.states)

	notified := make(map[string]sentNotification, 2)
	timeout := time.After(2 * time.Second)
	for len(notified) < 2 {
		select {
		case got := <-sent:
			notified[got.recvID] = got
		case <-timeout:
			t.Fatalf("timed out waiting for notifications, got %v", notified)
		}
	}
	assert.Contains(t, notified, "friend-1")
	assert.Contains(t, notified, "friend-2")
	for _, got := range notified {
		assert.Equal(t, int32(constant.FriendInfoUpdatedNotification), got.contentType)
	}
}
