package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/database"
)

type directTx struct{}

func (directTx) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

type clearedUserCache struct {
	cache.UserCache
	cleared map[string]bool
}

func (c clearedUserCache) DelUsersInfo(...string) cache.UserCache {
	c.cleared["info"] = true
	return c
}

func (c clearedUserCache) DelUsersGlobalRecvMsgOpt(...string) cache.UserCache {
	c.cleared["option"] = true
	return c
}

func (clearedUserCache) ChainExecDel(context.Context) error { return nil }

type anyUserDB struct{ database.User }

func (anyUserDB) UpdateByMap(context.Context, string, map[string]any) error { return nil }

// The message service caches the receive option on its own, it would use the old one for minutes.
func TestUserUpdateByMap_ClearsTheReceiveOption(t *testing.T) {
	c := clearedUserCache{cleared: map[string]bool{}}
	db := NewUserDatabase(anyUserDB{}, c, directTx{})
	require.NoError(t, db.UpdateByMap(context.Background(), "alice", map[string]any{"nickname": "a"}))
	require.Equal(t, map[string]bool{"info": true}, c.cleared)
	require.NoError(t, db.UpdateByMap(context.Background(), "alice", map[string]any{"global_recv_msg_opt": 2}))
	require.Equal(t, map[string]bool{"info": true, "option": true}, c.cleared)
}

type clearedFriendCache struct {
	cache.FriendCache
	cleared map[string]bool
}

func (c clearedFriendCache) DelFriendIDs(...string) cache.FriendCache {
	c.cleared["ids"] = true
	return c
}
func (c clearedFriendCache) DelFriends(string, []string) cache.FriendCache { return c }
func (c clearedFriendCache) DelMaxFriendVersion(...string) cache.FriendCache {
	return c
}
func (clearedFriendCache) ChainExecDel(context.Context) error { return nil }

type anyFriendDB struct{ database.Friend }

func (anyFriendDB) UpdateFriends(context.Context, string, []string, map[string]any) error { return nil }

// The cached friend IDs are sorted with pinned friends first.
func TestUpdateFriends_PinningClearsTheSortedIDs(t *testing.T) {
	c := clearedFriendCache{cleared: map[string]bool{}}
	db := NewFriendDatabase(anyFriendDB{}, nil, c, directTx{})
	require.NoError(t, db.UpdateFriends(context.Background(), "alice", []string{"bob"}, map[string]any{"remark": "b"}))
	require.Empty(t, c.cleared)
	require.NoError(t, db.UpdateFriends(context.Background(), "alice", []string{"bob"}, map[string]any{"is_pinned": true}))
	require.Equal(t, map[string]bool{"ids": true}, c.cleared)
}
