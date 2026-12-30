package push

import (
	"context"
	"testing"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/protocol/constant"
	pbpush "github.com/openimsdk/protocol/push"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/mcontext"
	"github.com/stretchr/testify/assert"
)

type fakeTokenDB struct {
	controller.PushDatabase
	deleted []string
}

func (d *fakeTokenDB) DelFcmToken(_ context.Context, userID string, _ int) error {
	d.deleted = append(d.deleted, userID)
	return nil
}

func TestDelUserPushToken_OnlyForOneself(t *testing.T) {
	for _, tc := range []struct {
		name, opUserID, userID string
		allowed                bool
	}{
		{"own token", "alice", "alice", true},
		{"administrator", "admin", "alice", true},
		{"token of another user", "mallory", "alice", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeTokenDB{}
			ctx := mcontext.WithOpUserIDContext(authverify.WithIMAdminUserIDs(context.Background(), []string{"admin"}), tc.opUserID)

			_, err := pushServer{database: db}.DelUserPushToken(ctx,
				&pbpush.DelUserPushTokenReq{UserID: tc.userID, PlatformID: constant.AndroidPlatformID})

			if tc.allowed {
				assert.NoError(t, err)
				assert.Equal(t, []string{tc.userID}, db.deleted)
			} else {
				assert.ErrorIs(t, err, errs.ErrNoPermission)
				assert.Empty(t, db.deleted)
			}
		})
	}
}
