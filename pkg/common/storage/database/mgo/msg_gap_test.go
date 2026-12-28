package mgo

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openimsdk/protocol/constant"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/event"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestFindSeqsGap(t *testing.T) {
	uri := os.Getenv("OPENIM_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set OPENIM_TEST_MONGO_URI to run the MongoDB integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var aggregates atomic.Int64
	monitor := &event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) {
		if e.CommandName == "aggregate" {
			aggregates.Add(1)
		}
	}}
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri).SetMonitor(monitor))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(ctx)
	db := client.Database("gap_test_" + primitive.NewObjectID().Hex())
	defer db.Drop(ctx)
	store, err := NewMsgMongo(db)
	if err != nil {
		t.Fatal(err)
	}
	block := func(id string, seq, timestamp int64) bson.M {
		return bson.M{"doc_id": id, "msgs": bson.A{bson.M{"msg": bson.M{"seq": seq, "send_time": timestamp}}}}
	}
	_, err = store.(*MsgMgo).coll.InsertMany(ctx, []any{
		block("a.b:9", 901, 900), block("a.b:10", 1001, 800), block("a.b:11", 1101, 0),
		block("axb:12", 1201, 1200), block("a.b:other:13", 1301, 1300),
		block("a.b:200000", 20000001, 1400),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range []int64{1501, 10000001} {
		aggregates.Store(0)
		msgs, err := store.FindSeqs(ctx, "a.b", []int64{seq})
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 1 || msgs[0].Msg.Seq != seq || msgs[0].Msg.SendTime != 800 || msgs[0].Msg.Status != constant.MsgStatusHasDeleted {
			t.Fatalf("expected a gap placeholder at %d with timestamp 800: %+v", seq, msgs)
		}
		t.Logf("seq=%d aggregates=%d", seq, aggregates.Load())
		if aggregates.Load() > 5 {
			t.Fatalf("too many aggregations for seq %d", seq)
		}
	}
}
