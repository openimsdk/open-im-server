package msgtransfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/open-im-server/v3/pkg/msgprocessor"
	"github.com/openimsdk/open-im-server/v3/pkg/rpcli"
	"github.com/openimsdk/open-im-server/v3/pkg/tools/batcher"
	"github.com/openimsdk/protocol/constant"
	pbconv "github.com/openimsdk/protocol/conversation"
	pbgroup "github.com/openimsdk/protocol/group"
	pbmsg "github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/tools/discovery"
)

// These tests pin down how messages flow from the "to redis" topic to the cache, the "to mongo" topic
// and the "to push" topic. Every dependency is an in-memory fake.

const maxMsgsPerInsert = 100 // same limit as the real controller

// fakeTransferDB records the calls in order. Seqs are allocated per conversation like the real database does.
type fakeTransferDB struct {
	controller.MsgTransferDatabase

	mu       sync.Mutex
	steps    []string
	maxSeq   map[string]int64
	toMongo  map[string][]*sdkws.MsgData
	toPush   map[string][]*sdkws.MsgData
	readSeqs map[string]map[string]int64

	cacheErr   error
	mongoMQErr error
	insertErr  error
	inserted   []*sdkws.MsgData
}

func newFakeTransferDB() *fakeTransferDB {
	return &fakeTransferDB{
		maxSeq:   make(map[string]int64),
		toMongo:  make(map[string][]*sdkws.MsgData),
		toPush:   make(map[string][]*sdkws.MsgData),
		readSeqs: make(map[string]map[string]int64),
	}
}

func (f *fakeTransferDB) BatchInsertChat2Cache(_ context.Context, conversationID string, msgs []*sdkws.MsgData) (int64, bool, map[string]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cacheErr != nil {
		return 0, false, nil, f.cacheErr
	}
	if len(msgs) > maxMsgsPerInsert {
		return 0, false, nil, errors.New("message count exceeds limit")
	}
	f.steps = append(f.steps, "cache")
	last := f.maxSeq[conversationID]
	read := make(map[string]int64)
	for i, m := range msgs {
		m.Seq = last + int64(i) + 1
		read[m.SendID] = m.Seq
	}
	f.maxSeq[conversationID] = last + int64(len(msgs))
	return last, last == 0, read, nil
}

func (f *fakeTransferDB) SetHasReadSeqs(context.Context, string, map[string]int64) error { return nil }

func (f *fakeTransferDB) SetHasReadSeqToDB(_ context.Context, conversationID string, seqs map[string]int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readSeqs[conversationID] = seqs
	return nil
}

func (f *fakeTransferDB) MsgToMongoMQ(_ context.Context, _, conversationID string, msgs []*sdkws.MsgData, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mongoMQErr != nil {
		return f.mongoMQErr
	}
	f.steps = append(f.steps, "mongo")
	f.toMongo[conversationID] = append(f.toMongo[conversationID], msgs...)
	return nil
}

func (f *fakeTransferDB) MsgToPushMQ(_ context.Context, _, conversationID string, m *sdkws.MsgData) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, "push")
	f.toPush[conversationID] = append(f.toPush[conversationID], m)
	return nil
}

func (f *fakeTransferDB) BatchInsertChat2DB(_ context.Context, _ string, msgs []*sdkws.MsgData, _ int64) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, msgs...)
	return nil
}

type fakeGroupRPC struct {
	pbgroup.GroupClient
}

func (fakeGroupRPC) GetGroupMemberUserIDs(context.Context, *pbgroup.GetGroupMemberUserIDsReq, ...grpc.CallOption) (*pbgroup.GetGroupMemberUserIDsResp, error) {
	return &pbgroup.GetGroupMemberUserIDsResp{UserIDs: []string{"alice", "bob", "carol"}}, nil
}

type fakeConversationRPC struct {
	pbconv.ConversationClient
	mu     sync.Mutex
	single []*pbconv.CreateSingleChatConversationsReq
	group  []*pbconv.CreateGroupChatConversationsReq
}

func (f *fakeConversationRPC) CreateSingleChatConversations(_ context.Context, in *pbconv.CreateSingleChatConversationsReq, _ ...grpc.CallOption) (*pbconv.CreateSingleChatConversationsResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.single = append(f.single, in)
	return &pbconv.CreateSingleChatConversationsResp{}, nil
}

func (f *fakeConversationRPC) CreateGroupChatConversations(_ context.Context, in *pbconv.CreateGroupChatConversationsReq, _ ...grpc.CallOption) (*pbconv.CreateGroupChatConversationsResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.group = append(f.group, in)
	return &pbconv.CreateGroupChatConversationsResp{}, nil
}

type fakeDiscovery struct {
	discovery.Conn
}

func (fakeDiscovery) GetConn(context.Context, string, ...grpc.DialOption) (grpc.ClientConnInterface, error) {
	return nil, nil
}

// fakeMQMessage tracks whether the queue offset was acknowledged.
type fakeMQMessage struct {
	key       string
	value     []byte
	mu        sync.Mutex
	marked    bool
	committed chan struct{}
}

func newMQMessage(t *testing.T, key string, m proto.Message) *fakeMQMessage {
	t.Helper()
	value, err := proto.Marshal(m)
	require.NoError(t, err)
	return &fakeMQMessage{key: key, value: value, committed: make(chan struct{}, 1)}
}

func (m *fakeMQMessage) Context() context.Context { return context.Background() }
func (m *fakeMQMessage) Key() string              { return m.key }
func (m *fakeMQMessage) Value() []byte            { return m.value }
func (m *fakeMQMessage) Mark() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.marked = true
}
func (m *fakeMQMessage) Commit() {
	select {
	case m.committed <- struct{}{}:
	default:
	}
}
func (m *fakeMQMessage) isMarked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.marked
}

func newTestHandler(t *testing.T, db *fakeTransferDB) (*OnlineHistoryRedisConsumerHandler, *fakeConversationRPC) {
	t.Helper()
	h, err := NewOnlineHistoryRedisConsumerHandler(context.Background(), fakeDiscovery{}, &Config{}, db)
	require.NoError(t, err)
	conv := &fakeConversationRPC{}
	h.groupClient = &rpcli.GroupClient{GroupClient: fakeGroupRPC{}}
	h.conversationClient = &rpcli.ConversationClient{ConversationClient: conv}
	return h, conv
}

func singleMsg(id string, options map[string]bool) *sdkws.MsgData {
	return &sdkws.MsgData{
		SendID: "alice", RecvID: "bob", ClientMsgID: id,
		SessionType: constant.SingleChatType, ContentType: constant.Text, Options: options,
	}
}

func wrap(msgs ...*sdkws.MsgData) []*ContextMsg {
	res := make([]*ContextMsg, 0, len(msgs))
	for _, m := range msgs {
		res = append(res, &ContextMsg{message: m, ctx: context.Background()})
	}
	return res
}

func clientIDs(msgs []*sdkws.MsgData) []string {
	res := make([]string, 0, len(msgs))
	for _, m := range msgs {
		res = append(res, m.ClientMsgID)
	}
	return res
}

func ctxClientIDs(msgs []*ContextMsg) []string {
	res := make([]string, 0, len(msgs))
	for _, m := range msgs {
		res = append(res, m.message.ClientMsgID)
	}
	return res
}

func TestCategorizeMessageLists(t *testing.T) {
	h := &OnlineHistoryRedisConsumerHandler{}
	storage, notStorage, storageN, notStorageN := h.categorizeMessageLists(wrap(
		singleMsg("chat", nil),
		singleMsg("typing", map[string]bool{constant.IsHistory: false}),
		singleMsg("notice", map[string]bool{constant.IsNotNotification: false, constant.IsSendMsg: false}),
		singleMsg("online-notice", map[string]bool{constant.IsNotNotification: false, constant.IsSendMsg: false, constant.IsHistory: false}),
	))
	require.Equal(t, []string{"chat"}, ctxClientIDs(storage))
	require.Equal(t, []string{"typing"}, ctxClientIDs(notStorage))
	require.Equal(t, []string{"notice"}, ctxClientIDs(storageN))
	require.Equal(t, []string{"online-notice"}, ctxClientIDs(notStorageN))
}

// A notification with IsSendMsg is delivered twice: as a chat message and as a notification.
// Only the chat copy may count as unread or trigger an offline push.
func TestCategorizeMessageLists_NotificationAlsoSentAsMessage(t *testing.T) {
	h := &OnlineHistoryRedisConsumerHandler{}
	storage, _, storageN, _ := h.categorizeMessageLists(wrap(singleMsg("both", map[string]bool{
		constant.IsNotNotification: false, constant.IsSendMsg: true,
		constant.IsOfflinePush: true, constant.IsUnreadCount: true,
	})))
	require.Equal(t, []string{"both"}, ctxClientIDs(storage))
	require.Equal(t, []string{"both"}, ctxClientIDs(storageN))

	chat, notice := msgprocessor.Options(storage[0].message.Options), msgprocessor.Options(storageN[0].message.Options)
	require.True(t, chat.IsNotNotification())
	require.True(t, chat.IsOfflinePush())
	require.True(t, chat.IsUnreadCount())
	require.False(t, notice.IsOfflinePush())
	require.False(t, notice.IsUnreadCount())
}

func TestHandleMsg_StoresBeforePushing(t *testing.T) {
	db := newFakeTransferDB()
	h, _ := newTestHandler(t, db)
	h.handleMsg(context.Background(), "alice_bob", "si_alice_bob", wrap(singleMsg("a", nil), singleMsg("b", nil)), nil)

	require.Equal(t, []string{"cache", "mongo", "push", "push"}, db.steps)
	require.Equal(t, []string{"a", "b"}, clientIDs(db.toMongo["si_alice_bob"]))
	pushed := db.toPush["si_alice_bob"]
	require.Equal(t, []string{"a", "b"}, clientIDs(pushed))
	require.Equal(t, []int64{1, 2}, []int64{pushed[0].Seq, pushed[1].Seq}, "pushed messages carry the stored seq")
}

func TestHandleMsg_NonStorageMessageIsOnlyPushed(t *testing.T) {
	db := newFakeTransferDB()
	h, conv := newTestHandler(t, db)
	h.handleMsg(context.Background(), "alice_bob", "si_alice_bob", nil, wrap(singleMsg("typing", nil)))
	require.Equal(t, []string{"push"}, db.steps)
	require.Zero(t, db.toPush["si_alice_bob"][0].Seq, "seq 0 tells the client the message is not in history")
	require.Empty(t, conv.single)
}

func TestHandleMsg_CreatesConversationOnlyOnce(t *testing.T) {
	ctx := context.Background()
	t.Run("single chat", func(t *testing.T) {
		h, conv := newTestHandler(t, newFakeTransferDB())
		h.handleMsg(ctx, "k", "si_alice_bob", wrap(singleMsg("a", nil)), nil)
		h.handleMsg(ctx, "k", "si_alice_bob", wrap(singleMsg("b", nil)), nil)
		require.Len(t, conv.single, 1)
		require.Equal(t, "si_alice_bob", conv.single[0].ConversationID)
		require.Equal(t, "alice", conv.single[0].SendID)
		require.Equal(t, "bob", conv.single[0].RecvID)
	})
	t.Run("group chat", func(t *testing.T) {
		h, conv := newTestHandler(t, newFakeTransferDB())
		m := &sdkws.MsgData{SendID: "alice", GroupID: "g1", SessionType: constant.ReadGroupChatType, ContentType: constant.Text}
		h.handleMsg(ctx, "g1", "sg_g1", wrap(m), nil)
		h.handleMsg(ctx, "g1", "sg_g1", wrap(proto.Clone(m).(*sdkws.MsgData)), nil)
		require.Len(t, conv.group, 1)
		require.Equal(t, "g1", conv.group[0].GroupID)
		require.Equal(t, []string{"alice", "bob", "carol"}, conv.group[0].UserIDs)
	})
}

func TestHandleNotification_UsesOwnSeqAndStoresBeforePushing(t *testing.T) {
	db := newFakeTransferDB()
	h, conv := newTestHandler(t, db)
	h.handleNotification(context.Background(), "k", "n_alice_bob", wrap(singleMsg("n1", nil)), wrap(singleMsg("n2", nil)))
	require.Equal(t, []string{"push", "cache", "mongo", "push"}, db.steps)
	require.Equal(t, []string{"n1"}, clientIDs(db.toMongo["n_alice_bob"]))
	require.Equal(t, []string{"n2", "n1"}, clientIDs(db.toPush["n_alice_bob"]))
	require.Empty(t, conv.single, "notifications never create a conversation")
}

func TestHandleMsg_NothingIsPushedWhenCacheWriteFails(t *testing.T) {
	db := newFakeTransferDB()
	db.cacheErr = errors.New("redis down")
	h, _ := newTestHandler(t, db)
	h.handleMsg(context.Background(), "k", "si_alice_bob", wrap(singleMsg("a", nil)), nil)
	h.handleNotification(context.Background(), "k", "n_alice_bob", wrap(singleMsg("n", nil)), nil)
	require.Empty(t, db.steps)
}

func TestDoSetReadSeq_KeepsLargestSeqPerUser(t *testing.T) {
	receipt := func(user string, readSeq int64, seqs ...int64) *sdkws.MsgData {
		detail, err := json.Marshal(&sdkws.MarkAsReadTips{MarkAsReadUserID: user, ConversationID: "si_alice_bob", HasReadSeq: readSeq, Seqs: seqs})
		require.NoError(t, err)
		content, err := json.Marshal(&sdkws.NotificationElem{Detail: string(detail)})
		require.NoError(t, err)
		return &sdkws.MsgData{ContentType: constant.HasReadReceipt, Content: content}
	}
	db := newFakeTransferDB()
	h := &OnlineHistoryRedisConsumerHandler{msgTransferDatabase: db}
	h.doSetReadSeq(context.Background(), wrap(
		receipt("bob", 8), receipt("bob", 5), receipt("alice", 0, 3, 9, 4),
		&sdkws.MsgData{ContentType: constant.HasReadReceipt, Content: []byte("broken")},
		singleMsg("chat", nil),
	))
	require.Equal(t, map[string]map[string]int64{"si_alice_bob": {"alice": 9, "bob": 8}}, db.readSeqs)
}

// runPipeline feeds the messages through the real batcher and waits until the last offset is committed.
func runPipeline(t *testing.T, h *OnlineHistoryRedisConsumerHandler, msgs []*fakeMQMessage) {
	t.Helper()
	require.NoError(t, h.redisMessageBatches.Start())
	go h.HandleUserHasReadSeqMessages(context.Background())
	for _, m := range msgs {
		require.NoError(t, h.HandlerRedisMessage(m))
	}
	select {
	case <-msgs[len(msgs)-1].committed:
	case <-time.After(10 * time.Second):
		t.Fatal("the last message was never committed")
	}
	h.redisMessageBatches.Close()
	h.Close()
}

func TestPipeline_KeepsOrderWithoutLossOrDuplicates(t *testing.T) {
	const conversations, perConversation = 7, 60 // 420 messages, below the batch size of 500
	db := newFakeTransferDB()
	h, _ := newTestHandler(t, db)

	var msgs []*fakeMQMessage
	for i := 0; i < perConversation; i++ {
		for c := 0; c < conversations; c++ {
			m := singleMsg(fmt.Sprintf("m%d", i), nil)
			m.RecvID = fmt.Sprintf("user%d", c)
			msgs = append(msgs, newMQMessage(t, m.RecvID, m))
		}
	}
	runPipeline(t, h, msgs)

	require.Len(t, db.toPush, conversations)
	for conversationID, pushed := range db.toPush {
		require.Len(t, pushed, perConversation, conversationID)
		require.Equal(t, clientIDs(pushed), clientIDs(db.toMongo[conversationID]), "mongo and push must see the same messages")
		for i, m := range pushed {
			require.Equal(t, fmt.Sprintf("m%d", i), m.ClientMsgID, conversationID)
			require.Equal(t, int64(i+1), m.Seq, conversationID)
		}
	}
}

type fakeSeqConversation struct {
	cache.SeqConversationCache
}

func (fakeSeqConversation) Malloc(context.Context, string, int64) (int64, error) { return 0, nil }

type fakeMsgCache struct {
	cache.MsgCache
}

func (fakeMsgCache) SetMessageBySeqs(context.Context, string, []*model.MsgInfoModel) error {
	return nil
}

type fakeProducer struct{ sent int }

func (f *fakeProducer) SendMessage(context.Context, string, []byte) error { f.sent++; return nil }
func (f *fakeProducer) Close() error                                      { return nil }

// The batcher groups up to 500 messages, but BatchInsertChat2Cache rejects more than 100 per conversation, so a burst
// in one conversation has to be stored in several parts.
// This test runs the real controller, so it also notices when the limit changes there.
func TestHandleMsg_BurstInOneConversationIsStoredInParts(t *testing.T) {
	for _, burst := range []int{maxMsgsPerInsert, maxMsgsPerInsert + 1, size} {
		toMongo, toPush := &fakeProducer{}, &fakeProducer{}
		db, err := controller.NewMsgTransferDatabase(nil, fakeMsgCache{}, nil, fakeSeqConversation{}, toMongo, toPush)
		require.NoError(t, err)
		h, _ := newTestHandler(t, newFakeTransferDB())
		h.msgTransferDatabase = readSeqStub{db}

		var msgs []*sdkws.MsgData
		for i := 0; i < burst; i++ {
			msgs = append(msgs, singleMsg(fmt.Sprintf("m%d", i), nil))
		}
		h.handleMsg(context.Background(), "alice_bob", "si_alice_bob", wrap(msgs...), nil)
		require.Equal(t, burst, toPush.sent, "burst of %d", burst)

		toPush.sent = 0
		h.handleNotification(context.Background(), "alice_bob", "n_alice_bob", wrap(msgs...), nil)
		require.Equal(t, burst, toPush.sent, "burst of %d notifications", burst)
	}
}

func TestPipeline_BurstInOneConversationKeepsOrder(t *testing.T) {
	const burst = 450
	db := newFakeTransferDB()
	h, conv := newTestHandler(t, db)
	var msgs []*fakeMQMessage
	for i := 0; i < burst; i++ {
		msgs = append(msgs, newMQMessage(t, "alice_bob", singleMsg(fmt.Sprintf("m%d", i), nil)))
	}
	runPipeline(t, h, msgs)
	pushed := db.toPush["si_alice_bob"]
	require.Len(t, pushed, burst)
	require.Equal(t, clientIDs(pushed), clientIDs(db.toMongo["si_alice_bob"]))
	for i, m := range pushed {
		require.Equal(t, fmt.Sprintf("m%d", i), m.ClientMsgID)
		require.Equal(t, int64(i+1), m.Seq)
	}
	require.Len(t, conv.single, 1, "the conversation is created only once")
}

// Single chats and system notifications between the same users share the queue key, but not the conversation.
func TestPipeline_ConversationsWithTheSameKeyAreNotMixed(t *testing.T) {
	db := newFakeTransferDB()
	h, _ := newTestHandler(t, db)
	var msgs []*fakeMQMessage
	for i, sessionType := range []int32{constant.SingleChatType, constant.NotificationChatType, constant.SingleChatType, constant.NotificationChatType} {
		m := singleMsg(fmt.Sprintf("m%d", i), nil)
		m.SessionType = sessionType
		msgs = append(msgs, newMQMessage(t, "alice_bob", m))
	}
	runPipeline(t, h, msgs)
	for conversationID, want := range map[string][]string{"si_alice_bob": {"m0", "m2"}, "sn_alice_bob": {"m1", "m3"}} {
		require.Equal(t, want, clientIDs(db.toMongo[conversationID]), conversationID)
		require.Equal(t, want, clientIDs(db.toPush[conversationID]), conversationID)
	}
}

// One batch mixes messages of several partitions. Marking a message only acknowledges its own partition, so every
// message has to be marked. Otherwise the other partitions are delivered again after a restart or a rebalance, and
// their messages are stored and pushed a second time.
func TestPipeline_EveryMessageOfABatchIsMarked(t *testing.T) {
	h, _ := newTestHandler(t, newFakeTransferDB())
	var msgs []*fakeMQMessage
	for i := 0; i < 20; i++ {
		m := singleMsg(fmt.Sprintf("m%d", i), nil)
		m.RecvID = fmt.Sprintf("user%d", i)
		msgs = append(msgs, newMQMessage(t, m.RecvID, m))
	}
	runPipeline(t, h, msgs)
	for _, m := range msgs {
		require.True(t, m.isMarked(), "message with key %s is not marked", m.key)
	}
}

// readSeqStub skips the read seq update, which is not part of the test.
type readSeqStub struct {
	controller.MsgTransferDatabase
}

func (readSeqStub) SetHasReadSeqs(context.Context, string, map[string]int64) error { return nil }

// The batcher does not recover, so a panic here would stop the whole msgtransfer process. Because the offset was not
// committed yet, the same message would stop it again after every restart.
func TestPipeline_UndecodableMessageIsSkipped(t *testing.T) {
	db := newFakeTransferDB()
	h, _ := newTestHandler(t, db)
	recovered := make(chan any, 2)
	do := h.redisMessageBatches.Do
	h.redisMessageBatches.Do = func(ctx context.Context, channelID int, val *batcher.Msg[ConsumerMessage]) {
		defer func() { recovered <- recover() }()
		do(ctx, channelID, val)
	}
	broken := &fakeMQMessage{key: "k", value: []byte("broken"), committed: make(chan struct{}, 1)}
	good := newMQMessage(t, "alice_bob", singleMsg("a", nil))
	runPipeline(t, h, []*fakeMQMessage{broken, good})
	require.Nil(t, <-recovered)
	require.Nil(t, <-recovered)
	require.True(t, broken.isMarked())
	require.Equal(t, []string{"a"}, clientIDs(db.toPush["si_alice_bob"]))
}

func TestHandleChatWs2Mongo_AcknowledgesOnlyStoredMessages(t *testing.T) {
	batch := &pbmsg.MsgDataToMongoByMQ{ConversationID: "si_alice_bob", MsgData: []*sdkws.MsgData{singleMsg("a", nil), singleMsg("b", nil)}}

	db := newFakeTransferDB()
	ok := newMQMessage(t, "k", batch)
	NewOnlineHistoryMongoConsumerHandler(db, &Config{}).HandleChatWs2Mongo(ok)
	require.Equal(t, []string{"a", "b"}, clientIDs(db.inserted))
	require.True(t, ok.isMarked())

	db = newFakeTransferDB()
	db.insertErr = errors.New("mongo down")
	failed := newMQMessage(t, "k", batch)
	NewOnlineHistoryMongoConsumerHandler(db, &Config{}).HandleChatWs2Mongo(failed)
	require.False(t, failed.isMarked(), "an unmarked message is delivered again")
}
