package controller

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/database"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/protocol/constant"
)

type readSeqs struct {
	cache.SeqUser
	userMax int64
}

func (r readSeqs) GetUserMinSeq(context.Context, string, string) (int64, error) { return 0, nil }
func (r readSeqs) GetUserMaxSeq(context.Context, string, string) (int64, error) {
	return r.userMax, nil
}

type readConversationSeqs struct{ cache.SeqConversationCache }

func (readConversationSeqs) GetMinSeq(context.Context, string) (int64, error) { return 1, nil }

type readMsgs struct {
	cache.MsgCache
	database.Msg
	msgs []*model.MsgInfoModel // seq = index + 1
}

func (r readMsgs) GetLastMessage(context.Context, string) (*model.MsgInfoModel, error) {
	return r.msgs[len(r.msgs)-1], nil
}

func (r readMsgs) GetMessageBySeqs(_ context.Context, _ string, seqs []int64) ([]*model.MsgInfoModel, error) {
	var res []*model.MsgInfoModel
	for _, seq := range seqs {
		res = append(res, r.msgs[seq-1])
	}
	return res, nil
}

func newReadDB(userMax int64, msgs ...*model.MsgDataModel) CommonMsgDatabase {
	r := readMsgs{}
	for i, m := range msgs {
		m.Seq = int64(i) + 1
		r.msgs = append(r.msgs, &model.MsgInfoModel{Msg: m})
	}
	return NewCommonMsgDatabase(r, r, readSeqs{userMax: userMax}, readConversationSeqs{}, nil)
}

// A user who left a group keeps the conversation, but must not see what was sent afterwards.
func TestGetLastMessage_StopsAtUserMaxSeq(t *testing.T) {
	msgs := func() []*model.MsgDataModel {
		return []*model.MsgDataModel{{ClientMsgID: "first"}, {ClientMsgID: "before leaving"}, {ClientMsgID: "after leaving"}}
	}
	for userMax, want := range map[int64]string{0: "after leaving", 2: "before leaving", 3: "after leaving", 9: "after leaving"} {
		res, err := newReadDB(userMax, msgs()...).GetLastMessage(context.Background(), []string{"sg_g1"}, "alice")
		require.NoError(t, err)
		require.Equal(t, want, res["sg_g1"].ClientMsgID, "user max seq %d", userMax)
	}

	deleted := msgs()
	deleted[1] = &model.MsgDataModel{Status: constant.MsgStatusHasDeleted}
	res, err := newReadDB(2, deleted...).GetLastMessage(context.Background(), []string{"sg_g1"}, "alice")
	require.NoError(t, err)
	require.Empty(t, res, "a placeholder of a missing message is not a message")
}

// Clients send seq 0 for a quoted message they cannot find in the conversation, for example when a quote is
// forwarded to another conversation. That does not mean that the quoted message was revoked.
func TestGetMessageBySeqs_QuoteWithoutSeqIsNotRevoked(t *testing.T) {
	content := `{"text":"reply","quoteMessage":{"clientMsgID":"q1","contentType":101,"content":"{\"content\":\"original\"}","seq":0}}`
	res, err := newReadDB(0, &model.MsgDataModel{ContentType: constant.Quote, Content: content}).
		GetMessageBySeqs(context.Background(), "si_alice_bob", "alice", []int64{1})
	require.NoError(t, err)
	require.Len(t, res, 1)
	var got struct {
		QuoteMessage struct {
			ContentType int32
			Content     string
		}
	}
	require.NoError(t, json.Unmarshal(res[0].Content, &got))
	require.Equal(t, int32(constant.Text), got.QuoteMessage.ContentType)
	require.Equal(t, `{"content":"original"}`, got.QuoteMessage.Content)
}
