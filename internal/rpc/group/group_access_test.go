package group

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/servererrs"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
	"github.com/openimsdk/open-im-server/v3/pkg/notification"
	"github.com/openimsdk/open-im-server/v3/pkg/notification/common_user"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	"github.com/openimsdk/protocol/constant"
	pbgroup "github.com/openimsdk/protocol/group"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	pbuser "github.com/openimsdk/protocol/user"
	"github.com/openimsdk/tools/db/pagination"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/mcontext"
)

// accessDB holds the group g1 with the owner alice and the member bob.
type accessDB struct {
	controller.GroupDatabase
	search   [2]string // keyword and group of the last member search
	requests int       // number of saved join requests
}

func (d *accessDB) TakeGroup(_ context.Context, groupID string) (*model.Group, error) {
	return &model.Group{GroupID: groupID, NeedVerification: constant.AllNeedVerification}, nil
}

func (d *accessDB) FindGroupMembers(_ context.Context, groupID string, userIDs []string) ([]*model.GroupMember, error) {
	roles := map[string]int32{"alice": constant.GroupOwner, "bob": constant.GroupOrdinaryUsers}
	var res []*model.GroupMember
	for _, id := range userIDs {
		if role, ok := roles[id]; ok {
			res = append(res, &model.GroupMember{GroupID: groupID, UserID: id, Nickname: id, FaceURL: "f", RoleLevel: role})
		}
	}
	return res, nil
}

func (d *accessDB) TakeGroupMember(_ context.Context, groupID string, userID string) (*model.GroupMember, error) {
	members, _ := d.FindGroupMembers(context.Background(), groupID, []string{userID})
	if len(members) == 0 {
		return nil, errs.ErrRecordNotFound.Wrap()
	}
	return members[0], nil
}

func (d *accessDB) SearchGroupMember(_ context.Context, keyword string, groupID string, _ pagination.Pagination) (int64, []*model.GroupMember, error) {
	d.search = [2]string{keyword, groupID}
	return 0, nil, nil
}

func (d *accessDB) CreateGroupRequest(context.Context, []*model.GroupRequest) error {
	d.requests++
	return nil
}

func (d *accessDB) TakeGroupRequest(context.Context, string, string) (*model.GroupRequest, error) {
	return nil, errs.ErrRecordNotFound.Wrap()
}

func (d *accessDB) GetGroupRoleLevelMemberIDs(context.Context, string, int32) ([]string, error) {
	return nil, nil
}

func (d *accessDB) FindGroupMemberUserID(context.Context, string) ([]string, error) {
	return []string{"alice", "bob"}, nil
}

func (d *accessDB) FindGroupMemberNum(context.Context, string) (uint32, error) { return 2, nil }

func (d *accessDB) TakeGroupOwner(context.Context, string) (*model.GroupMember, error) {
	return &model.GroupMember{UserID: "alice"}, nil
}

type accessUserRPC struct{ pbuser.UserClient }

func (accessUserRPC) GetDesignateUsers(_ context.Context, in *pbuser.GetDesignateUsersReq, _ ...grpc.CallOption) (*pbuser.GetDesignateUsersResp, error) {
	resp := &pbuser.GetDesignateUsersResp{}
	for _, id := range in.UserIDs {
		resp.UsersInfo = append(resp.UsersInfo, &sdkws.UserInfo{UserID: id, Nickname: id})
	}
	return resp, nil
}

func newAccessServer(db *accessDB) *groupServer {
	sender := &NotificationSender{
		db: db,
		getUsersInfo: func(_ context.Context, ids []string) ([]common_user.CommonUser, error) {
			var res []common_user.CommonUser
			for _, id := range ids {
				res = append(res, &sdkws.UserInfo{UserID: id})
			}
			return res, nil
		},
		NotificationSender: notification.NewNotificationSender(&config.Notification{}, notification.WithLocalSendMsg(func(context.Context, *msg.SendMsgReq) (*msg.SendMsgResp, error) {
			return &msg.SendMsgResp{}, nil
		})),
	}
	return &groupServer{
		db: db, notification: sender, config: &Config{},
		userClient: &rpcli.UserClient{UserClient: accessUserRPC{}}, webhookClient: webhook.NewWebhookClient(""),
	}
}

func accessAs(userID string) context.Context {
	return mcontext.WithOpUserIDContext(context.Background(), userID)
}

func TestJoinGroup_OnlyForOneself(t *testing.T) {
	db := &accessDB{}
	s := newAccessServer(db)
	req := &pbgroup.JoinGroupReq{GroupID: "g1", InviterUserID: "carol"}
	_, err := s.JoinGroup(accessAs("bob"), req)
	require.True(t, servererrs.ErrNoPermission.Is(err), "%v", err)
	require.Zero(t, db.requests)

	_, err = s.JoinGroup(accessAs("carol"), req)
	require.NoError(t, err)
	_, err = s.JoinGroup(authverify.WithTempAdmin(accessAs("imAdmin")), req)
	require.NoError(t, err)
	require.Equal(t, 2, db.requests)
}

// The permission is checked for GroupID, so the search has to stay in that group.
func TestGetGroupMemberList_SearchesTheCheckedGroup(t *testing.T) {
	db := &accessDB{}
	_, err := newAccessServer(db).GetGroupMemberList(accessAs("bob"), &pbgroup.GetGroupMemberListReq{GroupID: "g1", Keyword: "other group"})
	require.NoError(t, err)
	require.Equal(t, [2]string{"other group", "g1"}, db.search)
}
