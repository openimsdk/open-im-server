package msgtransfer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/webhook"
	"github.com/openimsdk/protocol/constant"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/tools/mcontext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type saveDB struct {
	controller.MsgTransferDatabase
	err error
}

func (d saveDB) BatchInsertChat2DB(context.Context, string, []*sdkws.MsgData, int64) error {
	return d.err
}

type saveMessage struct {
	value  []byte
	marked bool
}

func (m *saveMessage) Context() context.Context { return mcontext.NewCtx("op") }
func (m *saveMessage) Key() string              { return "key" }
func (m *saveMessage) Value() []byte            { return m.value }
func (m *saveMessage) Mark()                    { m.marked = true }
func (m *saveMessage) Commit()                  {}

func TestAfterMsgSaveDB_OnlyForSavedMessages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		saved bool
	}{
		{"saved", nil, true},
		{"insert failed", errors.New("mongo is down"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls <- struct{}{}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			conf := &Config{}
			conf.WebhooksConfig.URL = srv.URL
			conf.WebhooksConfig.AfterMsgSaveDB = config.AfterConfig{Enable: true, Timeout: 5}
			h := &OnlineHistoryMongoConsumerHandler{
				msgTransferDatabase: saveDB{err: tc.err}, config: conf, webhookClient: webhook.NewWebhookClient(srv.URL),
			}
			value, err := proto.Marshal(&pbmsg.MsgDataToMongoByMQ{ConversationID: "si_alice_bob", MsgData: []*sdkws.MsgData{
				{SendID: "alice", RecvID: "bob", SessionType: constant.SingleChatType, ContentType: constant.Text},
			}})
			require.NoError(t, err)
			msg := &saveMessage{value: value}

			h.HandleChatWs2Mongo(msg)

			wait := 5 * time.Second
			if !tc.saved {
				wait = 300 * time.Millisecond
			}
			called := false
			select {
			case <-calls:
				called = true
			case <-time.After(wait):
			}
			assert.Equal(t, tc.saved, called, "callback sent")
			assert.Equal(t, tc.saved, msg.marked)
		})
	}
}

func TestFilterAfterMsg_AttentionIDs(t *testing.T) {
	after := &config.AfterConfig{AttentionIds: []string{"bob", "group1"}}
	single := func(recvID string) *sdkws.MsgData {
		return &sdkws.MsgData{SessionType: constant.SingleChatType, ContentType: constant.Text, RecvID: recvID}
	}
	group := func(groupID string) *sdkws.MsgData {
		return &sdkws.MsgData{SessionType: constant.ReadGroupChatType, ContentType: constant.Text, GroupID: groupID}
	}
	assert.True(t, filterAfterMsg(single("bob"), after))
	assert.False(t, filterAfterMsg(single("carol"), after))
	assert.True(t, filterAfterMsg(group("group1"), after))
	assert.False(t, filterAfterMsg(group("group2"), after))
	assert.True(t, filterAfterMsg(single("carol"), &config.AfterConfig{}), "no list means everybody")
}
