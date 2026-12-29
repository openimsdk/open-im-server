package msg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
	"github.com/openimsdk/protocol/constant"
	pbchat "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
)

func TestWebhookBeforeMsgModifyOfflinePushInfo(t *testing.T) {
	for _, tc := range []struct {
		response string
		initial  *sdkws.OfflinePushInfo
		title    string
	}{
		{`{"offlinePushInfo":{"title":"new"}}`, nil, "new"},
		{`{}`, &sdkws.OfflinePushInfo{Title: "keep"}, "keep"},
		{`{"offlinePushInfo":{}}`, &sdkws.OfflinePushInfo{Title: "old"}, ""},
	} {
		t.Run(tc.response, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(tc.response)) }))
			defer server.Close()
			hook := webhook.NewWebhookClient(server.URL)
			before := &config.BeforeConfig{Enable: true, Timeout: 5}
			m := &msgServer{webhookClient: hook}
			data := &sdkws.MsgData{ContentType: constant.Text, OfflinePushInfo: tc.initial}
			if err := m.webhookBeforeMsgModify(context.Background(), before, &pbchat.SendMsgReq{MsgData: data}, nil); err != nil {
				t.Fatal(err)
			}
			if data.OfflinePushInfo == nil || data.OfflinePushInfo.Title != tc.title {
				t.Fatalf("unexpected offline push info: %v", data.OfflinePushInfo)
			}
		})
	}
}
