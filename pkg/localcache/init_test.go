package localcache

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache/cachekey"
)

// Every key a local cache uses has to be published, otherwise other services keep the old value until it expires.
func TestCacheEvict_PinnedConversationsArePublished(t *testing.T) {
	enabled := config.CacheConfig{Topic: "conversation", SlotNum: 1, SlotSize: 1}
	require.True(t, enabled.Enable())
	InitLocalCache(&config.LocalCache{Conversation: enabled})
	key := cachekey.GetPinnedConversationIDs("alice")
	require.Equal(t, []string{key}, GetPublishKeysByTopic([]string{"conversation"}, []string{key})["conversation"])
}
