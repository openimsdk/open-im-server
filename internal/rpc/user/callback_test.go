package user

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
	"github.com/openimsdk/protocol/sdkws"
	pbuser "github.com/openimsdk/protocol/user"
	"github.com/openimsdk/protocol/wrapperspb"
)

func TestWebhookBeforeUpdateUserInfoEx(t *testing.T) {
	for _, tc := range []struct{ response, face, ex, name string }{
		{`{"faceURL":"url","ex":"extra"}`, "url", "extra", "keep"},
		{`{"faceURL":"","ex":"","nickName":""}`, "", "", ""},
	} {
		t.Run(tc.response, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(tc.response)) }))
			defer server.Close()
			hook := webhook.NewWebhookClient(server.URL)
			before := &config.BeforeConfig{Enable: true, Timeout: 5}
			s := &userServer{webhookClient: hook}
			info := &sdkws.UserInfoWithEx{UserID: "u", Nickname: wrapperspb.String("keep")}
			if err := s.webhookBeforeUpdateUserInfoEx(context.Background(), before, &pbuser.UpdateUserInfoExReq{UserInfo: info}); err != nil {
				t.Fatal(err)
			}
			if info.FaceURL == nil || info.FaceURL.Value != tc.face || info.Ex == nil || info.Ex.Value != tc.ex || info.Nickname == nil || info.Nickname.Value != tc.name {
				t.Fatalf("unexpected user info: %v", info)
			}
		})
	}
}
