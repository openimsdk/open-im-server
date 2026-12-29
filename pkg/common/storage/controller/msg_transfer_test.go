package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/proto"

	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/database"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/protocol/constant"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
)

// These tests pin down the storage half of the message pipeline (seq allocation,
// cache write, MongoDB block write) using in-memory fakes only.

const testConversationID = "si_alice_bob"

// fakeSeqConversation allocates seqs like the real cache: Malloc returns the max seq before the allocation.
type fakeSeqConversation struct {
	cache.SeqConversationCache
	max map[string]int64
	err error
}

func (f *fakeSeqConversation) Malloc(_ context.Context, conversationID string, size int64) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	last := f.max[conversationID]
	f.max[conversationID] = last + size
	return last, nil
}

type fakeMsgCache struct {
	cache.MsgCache
	msgs map[int64]string // seq -> clientMsgID
	err  error
}

func (f *fakeMsgCache) SetMessageBySeqs(_ context.Context, _ string, msgs []*model.MsgInfoModel) error {
	if f.err != nil {
		return f.err
	}
	for _, m := range msgs {
		f.msgs[m.Msg.Seq] = m.Msg.ClientMsgID
	}
	return nil
}

// fakeMsgDoc mimics the msg collection: a unique index on doc_id and positional updates inside a doc.
type fakeMsgDoc struct {
	database.Msg
	docs         map[string]*model.MsgDocModel
	beforeCreate func(doc *model.MsgDocModel)
	updateErr    error
}

func (f *fakeMsgDoc) UpdateMsg(_ context.Context, docID string, index int64, key string, value any) (*mongo.UpdateResult, error) {
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	doc, ok := f.docs[docID]
	if !ok {
		return &mongo.UpdateResult{}, nil
	}
	if key != "msg" {
		return nil, fmt.Errorf("unexpected key %q", key)
	}
	doc.Msg[index].Msg = value.(*model.MsgDataModel)
	return &mongo.UpdateResult{MatchedCount: 1}, nil
}

func (f *fakeMsgDoc) Create(_ context.Context, doc *model.MsgDocModel) error {
	if hook := f.beforeCreate; hook != nil {
		f.beforeCreate = nil
		hook(doc)
	}
	if _, ok := f.docs[doc.DocID]; ok {
		return mongo.WriteException{WriteErrors: []mongo.WriteError{{Code: 11000}}}
	}
	f.docs[doc.DocID] = doc
	return nil
}

// stored returns every persisted message as seq -> clientMsgID, checking that each one sits in the slot its seq maps to.
func (f *fakeMsgDoc) stored(t *testing.T) map[int64]string {
	t.Helper()
	var table model.MsgDocModel
	res := make(map[int64]string)
	for docID, doc := range f.docs {
		require.Len(t, doc.Msg, int(table.GetSingleGocMsgNum()))
		for i, info := range doc.Msg {
			if info.Msg == nil {
				continue
			}
			require.Equal(t, docID, table.GetDocID(testConversationID, info.Msg.Seq), "message is in the wrong doc")
			require.Equal(t, int64(i), table.GetMsgIndex(info.Msg.Seq), "message is in the wrong slot")
			res[info.Msg.Seq] = info.Msg.ClientMsgID
		}
	}
	return res
}

type sentMessage struct {
	key   string
	value []byte
}

type fakeProducer struct {
	sent []sentMessage
	err  error
}

func (f *fakeProducer) SendMessage(_ context.Context, key string, value []byte) error {
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sentMessage{key: key, value: value})
	return nil
}

func (f *fakeProducer) Close() error { return nil }

type transferFixture struct {
	db    MsgTransferDatabase
	seq   *fakeSeqConversation
	cache *fakeMsgCache
	doc   *fakeMsgDoc
	mongo *fakeProducer
	push  *fakeProducer
}

func newTransferFixture(t *testing.T) *transferFixture {
	t.Helper()
	f := &transferFixture{
		seq:   &fakeSeqConversation{max: make(map[string]int64)},
		cache: &fakeMsgCache{msgs: make(map[int64]string)},
		doc:   &fakeMsgDoc{docs: make(map[string]*model.MsgDocModel)},
		mongo: &fakeProducer{},
		push:  &fakeProducer{},
	}
	db, err := NewMsgTransferDatabase(f.doc, f.cache, nil, f.seq, f.mongo, f.push)
	require.NoError(t, err)
	f.db = db
	return f
}

func newMsgs(sendID string, from, count int) []*sdkws.MsgData {
	msgs := make([]*sdkws.MsgData, 0, count)
	for i := from; i < from+count; i++ {
		msgs = append(msgs, &sdkws.MsgData{SendID: sendID, ClientMsgID: fmt.Sprintf("c%d", i)})
	}
	return msgs
}

// newSeqMsgs builds messages which already own seqs [from, from+count), clientMsgID is "c<seq>".
func newSeqMsgs(from, count int) []*sdkws.MsgData {
	msgs := newMsgs("alice", from, count)
	for i, m := range msgs {
		m.Seq = int64(from + i)
	}
	return msgs
}

func expectStored(from, count int) map[int64]string {
	res := make(map[int64]string, count)
	for seq := from; seq < from+count; seq++ {
		res[int64(seq)] = fmt.Sprintf("c%d", seq)
	}
	return res
}

func TestBatchInsertChat2Cache_AllocatesContinuousSeqInOrder(t *testing.T) {
	f := newTransferFixture(t)
	ctx := context.Background()

	first := append(newMsgs("alice", 1, 2), newMsgs("bob", 3, 1)...)
	lastSeq, isNew, readSeqs, err := f.db.BatchInsertChat2Cache(ctx, testConversationID, first)
	require.NoError(t, err)
	require.Equal(t, int64(0), lastSeq, "returns the max seq before this batch")
	require.True(t, isNew, "the first batch creates the conversation")
	require.Equal(t, map[string]int64{"alice": 2, "bob": 3}, readSeqs, "each sender has read up to their own last message")

	lastSeq, isNew, readSeqs, err = f.db.BatchInsertChat2Cache(ctx, testConversationID, newMsgs("alice", 4, 2))
	require.NoError(t, err)
	require.Equal(t, int64(3), lastSeq)
	require.False(t, isNew)
	require.Equal(t, map[string]int64{"alice": 5}, readSeqs)

	require.Equal(t, expectStored(1, 5), f.cache.msgs)
}

func TestBatchInsertChat2Cache_ConversationsDoNotShareSeq(t *testing.T) {
	f := newTransferFixture(t)
	a, b := newMsgs("alice", 1, 2), newMsgs("alice", 3, 1)
	_, _, _, err := f.db.BatchInsertChat2Cache(context.Background(), testConversationID, a)
	require.NoError(t, err)
	_, isNew, _, err := f.db.BatchInsertChat2Cache(context.Background(), "sg_group", b)
	require.NoError(t, err)
	require.True(t, isNew)
	require.Equal(t, int64(1), b[0].Seq)
}

func TestBatchInsertChat2Cache_FailuresAreReported(t *testing.T) {
	ctx := context.Background()

	t.Run("seq allocation fails", func(t *testing.T) {
		f := newTransferFixture(t)
		f.seq.err = errors.New("redis down")
		_, _, _, err := f.db.BatchInsertChat2Cache(ctx, testConversationID, newMsgs("alice", 1, 1))
		require.ErrorIs(t, err, f.seq.err)
		require.Empty(t, f.cache.msgs)
	})

	t.Run("a seq whose cache write failed is never reused", func(t *testing.T) {
		f := newTransferFixture(t)
		f.cache.err = errors.New("redis down")
		_, _, _, err := f.db.BatchInsertChat2Cache(ctx, testConversationID, newMsgs("alice", 1, 2))
		require.ErrorIs(t, err, f.cache.err)

		f.cache.err = nil
		_, _, _, err = f.db.BatchInsertChat2Cache(ctx, testConversationID, newMsgs("alice", 3, 1))
		require.NoError(t, err)
		require.Equal(t, map[int64]string{3: "c3"}, f.cache.msgs)
	})

	t.Run("invalid batch size does not consume seqs", func(t *testing.T) {
		f := newTransferFixture(t)
		_, _, _, err := f.db.BatchInsertChat2Cache(ctx, testConversationID, nil)
		require.Error(t, err)
		_, _, _, err = f.db.BatchInsertChat2Cache(ctx, testConversationID, newMsgs("alice", 1, 101))
		require.Error(t, err)
		require.Empty(t, f.seq.max)
	})
}

func TestBatchInsertChat2DB_StoresEveryMessageInItsSlot(t *testing.T) {
	// 100 messages per doc, so these ranges cover: inside one doc, exactly one doc, and crossing doc boundaries.
	for _, tt := range []struct{ from, count, docs int }{
		{1, 1, 1},
		{1, 100, 1},
		{100, 2, 2},
		{95, 111, 3},
	} {
		t.Run(fmt.Sprintf("from %d count %d", tt.from, tt.count), func(t *testing.T) {
			f := newTransferFixture(t)
			msgs := newSeqMsgs(tt.from, tt.count)
			require.NoError(t, f.db.BatchInsertChat2DB(context.Background(), testConversationID, msgs, 0))
			require.Equal(t, expectStored(tt.from, tt.count), f.doc.stored(t))
			require.Len(t, f.doc.docs, tt.docs)
		})
	}
}

func TestBatchInsertChat2DB_AppendsToExistingDoc(t *testing.T) {
	f := newTransferFixture(t)
	ctx := context.Background()
	require.NoError(t, f.db.BatchInsertChat2DB(ctx, testConversationID, newSeqMsgs(1, 98), 0))
	require.NoError(t, f.db.BatchInsertChat2DB(ctx, testConversationID, newSeqMsgs(99, 5), 98))
	require.Equal(t, expectStored(1, 103), f.doc.stored(t))
}

func TestBatchInsertChat2DB_RedeliveryIsIdempotent(t *testing.T) {
	f := newTransferFixture(t)
	ctx := context.Background()
	require.NoError(t, f.db.BatchInsertChat2DB(ctx, testConversationID, newSeqMsgs(1, 120), 0))
	// The queue delivers a middle batch again, which also crosses a doc boundary.
	require.NoError(t, f.db.BatchInsertChat2DB(ctx, testConversationID, newSeqMsgs(90, 20), 0))
	require.Equal(t, expectStored(1, 120), f.doc.stored(t))
}

func TestBatchInsertChat2DB_ConcurrentDocCreation(t *testing.T) {
	f := newTransferFixture(t)
	// Another consumer creates the same doc, holding seq 1, between our update attempt and our insert.
	f.doc.beforeCreate = func(doc *model.MsgDocModel) {
		other := &model.MsgDocModel{DocID: doc.DocID, Msg: make([]*model.MsgInfoModel, len(doc.Msg))}
		for i := range other.Msg {
			other.Msg[i] = &model.MsgInfoModel{}
		}
		other.Msg[0].Msg = &model.MsgDataModel{Seq: 1, ClientMsgID: "c1"}
		f.doc.docs[doc.DocID] = other
	}
	require.NoError(t, f.db.BatchInsertChat2DB(context.Background(), testConversationID, newSeqMsgs(2, 3), 1))
	require.Equal(t, expectStored(1, 4), f.doc.stored(t))
}

func TestBatchInsertChat2DB_RejectsBrokenSeqBeforeWriting(t *testing.T) {
	f := newTransferFixture(t)
	msgs := newSeqMsgs(1, 3)
	msgs[2].Seq = 5
	require.Error(t, f.db.BatchInsertChat2DB(context.Background(), testConversationID, msgs, 0))
	require.Empty(t, f.doc.docs)
	require.Error(t, f.db.BatchInsertChat2DB(context.Background(), testConversationID, nil, 0))
}

func TestBatchInsertChat2DB_ReportsDatabaseError(t *testing.T) {
	f := newTransferFixture(t)
	f.doc.updateErr = errors.New("mongo down")
	err := f.db.BatchInsertChat2DB(context.Background(), testConversationID, newSeqMsgs(1, 1), 0)
	require.ErrorIs(t, err, f.doc.updateErr)
}

func TestBatchInsertChat2DB_MarksSendingAsSuccess(t *testing.T) {
	f := newTransferFixture(t)
	msgs := newSeqMsgs(1, 1)
	msgs[0].Status = constant.MsgStatusSending
	require.NoError(t, f.db.BatchInsertChat2DB(context.Background(), testConversationID, msgs, 0))
	require.Equal(t, int32(constant.MsgStatusSendSuccess), f.doc.docs["si_alice_bob:0"].Msg[0].Msg.Status)
}

func TestMsgToQueues(t *testing.T) {
	ctx := context.Background()
	f := newTransferFixture(t)
	msgs := newSeqMsgs(7, 2)

	require.NoError(t, f.db.MsgToMongoMQ(ctx, "alice_bob", testConversationID, msgs, 6))
	require.Len(t, f.mongo.sent, 1, "a batch is one queue message, so it is stored as a whole")
	require.Equal(t, "alice_bob", f.mongo.sent[0].key)
	var toMongo pbmsg.MsgDataToMongoByMQ
	require.NoError(t, proto.Unmarshal(f.mongo.sent[0].value, &toMongo))
	require.Equal(t, testConversationID, toMongo.ConversationID)
	require.Equal(t, int64(6), toMongo.LastSeq)
	require.Len(t, toMongo.MsgData, 2)
	require.True(t, proto.Equal(msgs[1], toMongo.MsgData[1]))

	require.NoError(t, f.db.MsgToPushMQ(ctx, "alice_bob", testConversationID, msgs[0]))
	require.Len(t, f.push.sent, 1)
	var toPush pbmsg.PushMsgDataToMQ
	require.NoError(t, proto.Unmarshal(f.push.sent[0].value, &toPush))
	require.True(t, proto.Equal(msgs[0], toPush.MsgData))

	f.mongo.err, f.push.err = errors.New("mongo topic down"), errors.New("push topic down")
	require.ErrorIs(t, f.db.MsgToMongoMQ(ctx, "k", testConversationID, msgs, 6), f.mongo.err)
	require.ErrorIs(t, f.db.MsgToPushMQ(ctx, "k", testConversationID, msgs[0]), f.push.err)
}
