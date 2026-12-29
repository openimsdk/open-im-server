package redis

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/openimsdk/tools/errs"
)

// scriptRecorder answers every command itself, so nothing is sent to a server.
type scriptRecorder struct {
	redis.Hook
	script string
}

func (r *scriptRecorder) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		r.script, _ = cmd.Args()[1].(string)
		return errors.New("recorded")
	}
}

func (r *scriptRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *scriptRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// While a new segment is loaded from the database the key is locked, but the batch reads of the max seq do not check
// the lock. If the script moved CURR to the end of the segment, clients would treat seqs without a message as synced
// and drop the real messages which get these seqs later.
func TestMallocScript_LockedKeyKeepsCurrentSeq(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "unused.invalid:0"})
	defer rdb.Close()
	recorder := &scriptRecorder{}
	rdb.AddHook(recorder)
	_, err := NewSeqConversationCacheRedis(rdb, nil).(*seqConversationCacheRedis).malloc(context.Background(), "key", 1)
	require.EqualError(t, errs.Unwrap(err), "recorded")

	_, exceeded, ok := strings.Cut(recorder.script, "if max_seq > last_seq then")
	require.True(t, ok)
	exceeded, _, ok = strings.Cut(exceeded, "return result")
	require.True(t, ok)
	require.Contains(t, exceeded, `"HSET", key, "LOCK"`)
	require.NotContains(t, exceeded, `"HSET", key, "CURR"`)
	require.NotContains(t, exceeded, `"HSET", key, "TIME"`)
}
