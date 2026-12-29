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

// rulesDB holds one group with the owner alice and the member bob.
type rulesDB struct {
	controller.GroupDatabase
	status   int32
	search   [2]string // keyword and group of the last member search
	written  []string  // names of the write calls
	requests []*model.GroupRequest
}

func (d *rulesDB) TakeGroup(_ context.Context, groupID string) (*model.Group, error) {
	return &model.Group{GroupID: groupID, Status: d.status, NeedVerification: constant.AllNeedVerification}, nil
}

func (d *rulesDB) FindGroup(context.Context, []string) ([]*model.Group, error) {
	return []*model.Group{{GroupID: "g1"}}, nil
}

func (d *rulesDB) FindGroupMembers(_ context.Context, groupID string, userIDs []string) ([]*model.GroupMember, error) {
	roles := map[string]int32{"alice": constant.GroupOwner, "bob": constant.GroupOrdinaryUsers, "carol": constant.GroupOrdinaryUsers}
	var res []*model.GroupMember
	for _, id := range userIDs {
		if role, ok := roles[id]; ok {
			res = append(res, &model.GroupMember{GroupID: groupID, UserID: id, Nickname: id, FaceURL: "f", RoleLevel: role})
		}
	}
	return res, nil
}

func (d *rulesDB) FindGroupsOwner(context.Context, []string) ([]*model.GroupMember, error) {
	return nil, nil
}

func (d *rulesDB) GetGroupRoleLevelMemberIDs(context.Context, string, int32) ([]string, error) {
	return nil, nil
}

func (d *rulesDB) MapGroupMemberNum(context.Context, []string) (map[string]uint32, error) {
	return map[string]uint32{"g1": 3}, nil
}

func (d *rulesDB) TakeGroupMember(context.Context, string, string) (*model.GroupMember, error) {
	return nil, errs.ErrRecordNotFound.Wrap()
}

func (d *rulesDB) SearchGroupMember(_ context.Context, keyword string, groupID string, _ pagination.Pagination) (int64, []*model.GroupMember, error) {
	d.search = [2]string{keyword, groupID}
	return 0, nil, nil
}

func (d *rulesDB) UpdateGroup(context.Context, string, map[string]any) error {
	d.written = append(d.written, "UpdateGroup")
	return nil
}

func (d *rulesDB) TransferGroupOwner(context.Context, string, string, string, int32) error {
	d.written = append(d.written, "TransferGroupOwner")
	return nil
}

func (d *rulesDB) CreateGroupRequest(_ context.Context, requests []*model.GroupRequest) error {
	d.written = append(d.written, "CreateGroupRequest")
	return nil
}

func (d *rulesDB) TakeGroupRequest(context.Context, string, string) (*model.GroupRequest, error) {
	return nil, errs.ErrRecordNotFound.Wrap()
}

func (d *rulesDB) FindGroupMemberUserID(context.Context, string) ([]string, error) {
	return []string{"alice", "bob"}, nil
}

func (d *rulesDB) FindGroupMemberNum(context.Context, string) (uint32, error) { return 3, nil }

func (d *rulesDB) TakeGroupOwner(context.Context, string) (*model.GroupMember, error) {
	return &model.GroupMember{UserID: "alice"}, nil
}

func (d *rulesDB) FindGroupRequests(context.Context, string, []string) ([]*model.GroupRequest, error) {
	return d.requests, nil
}

func (d *rulesDB) PageGroupRequestUser(context.Context, string, []string, []int, pagination.Pagination) (int64, []*model.GroupRequest, error) {
	return int64(len(d.requests)), d.requests, nil
}

type rulesUserRPC struct{ pbuser.UserClient }

func (rulesUserRPC) GetDesignateUsers(_ context.Context, in *pbuser.GetDesignateUsersReq, _ ...grpc.CallOption) (*pbuser.GetDesignateUsersResp, error) {
	resp := &pbuser.GetDesignateUsersResp{}
	for _, id := range in.UserIDs {
		resp.UsersInfo = append(resp.UsersInfo, &sdkws.UserInfo{UserID: id, Nickname: "name of " + id})
	}
	return resp, nil
}

func newRulesServer(db *rulesDB) *groupServer {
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
		db: db, notification: sender, config: &Config{}, adminUserIDs: []string{"imAdmin"},
		userClient: &rpcli.UserClient{UserClient: rulesUserRPC{}}, webhookClient: webhook.NewWebhookClient(""),
	}
}

func rulesAs(userID string) context.Context {
	return mcontext.WithOpUserIDContext(context.Background(), userID)
}

func TestMuteGroup_DismissedGroupStaysDismissed(t *testing.T) {
	db := &rulesDB{status: constant.GroupStatusDismissed}
	s := newRulesServer(db)
	_, err := s.MuteGroup(rulesAs("alice"), &pbgroup.MuteGroupReq{GroupID: "g1"})
	require.True(t, servererrs.ErrDismissedAlready.Is(err), "%v", err)
	_, err = s.CancelMuteGroup(rulesAs("alice"), &pbgroup.CancelMuteGroupReq{GroupID: "g1"})
	require.True(t, servererrs.ErrDismissedAlready.Is(err), "%v", err)
	require.Empty(t, db.written)
}

// Transferring from an ordinary member would leave the real owner in place and make a second one.
func TestTransferGroupOwner_OldOwnerMustBeTheOwner(t *testing.T) {
	db := &rulesDB{}
	s := newRulesServer(db)
	admin := authverify.WithTempAdmin(rulesAs("imAdmin"))
	_, err := s.TransferGroupOwner(admin, &pbgroup.TransferGroupOwnerReq{GroupID: "g1", OldOwnerUserID: "bob", NewOwnerUserID: "carol"})
	require.True(t, errs.ErrArgs.Is(err), "%v", err)
	require.Empty(t, db.written)
	_, err = s.TransferGroupOwner(admin, &pbgroup.TransferGroupOwnerReq{GroupID: "g1", OldOwnerUserID: "alice", NewOwnerUserID: "carol"})
	require.NoError(t, err)
	require.Equal(t, []string{"TransferGroupOwner"}, db.written)
}

func TestGetGroupUsersReqApplicationList_HasTheApplicant(t *testing.T) {
	db := &rulesDB{requests: []*model.GroupRequest{{GroupID: "g1", UserID: "dave"}}}
	resp, err := newRulesServer(db).GetGroupUsersReqApplicationList(authverify.WithTempAdmin(rulesAs("imAdmin")), &pbgroup.GetGroupUsersReqApplicationListReq{GroupID: "g1", UserIDs: []string{"dave"}})
	require.NoError(t, err)
	require.Len(t, resp.GroupRequests, 1)
	require.Equal(t, "name of dave", resp.GroupRequests[0].UserInfo.GetNickname())
}

func TestGetSpecifiedUserGroupRequestInfo_GroupWithoutOwner(t *testing.T) {
	db := &rulesDB{requests: []*model.GroupRequest{{GroupID: "g1", UserID: "dave"}}}
	resp, err := newRulesServer(db).GetSpecifiedUserGroupRequestInfo(rulesAs("dave"), &pbgroup.GetSpecifiedUserGroupRequestInfoReq{GroupID: "g1", UserID: "dave"})
	require.NoError(t, err)
	require.Len(t, resp.GroupRequests, 1)
	_, err = newRulesServer(db).GetSpecifiedUserGroupRequestInfo(rulesAs("bob"), &pbgroup.GetSpecifiedUserGroupRequestInfoReq{GroupID: "g1", UserID: "dave"})
	require.True(t, errs.ErrNoPermission.Is(err), "%v", err)
}
