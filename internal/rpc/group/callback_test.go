package group

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	pbgroup "github.com/openimsdk/protocol/group"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/protocol/wrapperspb"
	"github.com/stretchr/testify/assert"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
)

func TestWebhookBeforeSetGroupInfo(t *testing.T) {
	str, num := wrapperspb.String, wrapperspb.Int32
	before := &config.BeforeConfig{Enable: true, Timeout: 5}
	for _, tc := range []struct {
		name, response, id, groupName, face, intro string
	}{
		{"allow", `{"actionCode":0}`, "g", "name", "face", "intro"},
		{"partial", `{"groupID":null,"groupName":"new"}`, "g", "new", "face", "intro"},
		{"empty", `{"groupID":"","groupName":"","faceURL":"","introduction":""}`, "g", "name", "face", "intro"},
		{"replace", `{"groupID":"g2","faceURL":"url","introduction":"text"}`, "g2", "name", "url", "text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, tc.response)
			}))
			defer server.Close()
			g := &groupServer{webhookClient: webhook.NewWebhookClient(server.URL)}
			ctx := context.Background()
			info := &sdkws.GroupInfoForSet{GroupID: "g", GroupName: "name", FaceURL: "face", Introduction: "intro"}
			assert.NoError(t, g.webhookBeforeSetGroupInfo(ctx, before, &pbgroup.SetGroupInfoReq{GroupInfoForSet: info}))
			assert.Equal(t, &sdkws.GroupInfoForSet{GroupID: tc.id, GroupName: tc.groupName, FaceURL: tc.face, Introduction: tc.intro}, info)

			req := &pbgroup.SetGroupInfoExReq{GroupID: "g", GroupName: str("name"), FaceURL: str("face"), Introduction: str("intro"), NeedVerification: num(1)}
			want := &pbgroup.SetGroupInfoExReq{GroupID: tc.id, GroupName: str(tc.groupName), FaceURL: str(tc.face), Introduction: str(tc.intro), NeedVerification: num(1)}
			if tc.name == "empty" {
				want.GroupName, want.FaceURL, want.Introduction = str(""), str(""), str("")
			}
			assert.NoError(t, g.webhookBeforeSetGroupInfoEx(ctx, before, req))
			assert.Equal(t, want, req)
		})
	}
}

func TestWebhookBeforeSetGroupInfoExFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"ex":"extra","needVerification":0,"lookMemberInfo":1,"applyMemberFriend":0}`)
	}))
	defer server.Close()
	g := &groupServer{webhookClient: webhook.NewWebhookClient(server.URL)}
	req := &pbgroup.SetGroupInfoExReq{GroupID: "g", NeedVerification: wrapperspb.Int32(1)}
	assert.NoError(t, g.webhookBeforeSetGroupInfoEx(context.Background(), &config.BeforeConfig{Enable: true, Timeout: 5}, req))
	assert.Equal(t, &pbgroup.SetGroupInfoExReq{
		GroupID: "g", Ex: wrapperspb.String("extra"), NeedVerification: wrapperspb.Int32(0),
		LookMemberInfo: wrapperspb.Int32(1), ApplyMemberFriend: wrapperspb.Int32(0),
	}, req)
}

func TestWebhookBeforeMembersJoinGroup(t *testing.T) {
	const response = `{"memberCallbackList":[null,{}, {"userID":"unknown","ex":"bad"}, {"userID":"u","nickname":"new","muteEndTime":1234}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, response)
	}))
	defer server.Close()
	g := &groupServer{webhookClient: webhook.NewWebhookClient(server.URL)}
	member := &model.GroupMember{UserID: "u", Ex: "keep"}
	if err := g.webhookBeforeMembersJoinGroup(context.Background(), &config.BeforeConfig{Enable: true, Timeout: 5}, []*model.GroupMember{member}, "g", ""); err != nil {
		t.Fatal(err)
	}
	if member.Nickname != "new" || member.Ex != "keep" || !member.MuteEndTime.Equal(time.UnixMilli(1234)) {
		t.Fatalf("unexpected member: %+v", member)
	}
}
