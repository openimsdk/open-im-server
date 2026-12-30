package controller

import (
	"context"
	"testing"

	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type s3TestInfo struct {
	database.ObjectInfo
	log *[]string
}

func (d s3TestInfo) Delete(_ context.Context, engine string, names []string) error {
	for _, name := range names {
		*d.log = append(*d.log, "delete "+engine+" "+name)
	}
	return nil
}

type s3TestCache struct {
	cache.ObjectCache
	log   *[]string
	names []string
}

func (c s3TestCache) DelObjectName(engine string, names ...string) cache.ObjectCache {
	for _, name := range names {
		c.names = append(c.names, "uncache "+engine+" "+name)
	}
	return c
}

func (c s3TestCache) ChainExecDel(context.Context) error {
	*c.log = append(*c.log, c.names...)
	return nil
}

func TestS3DeleteSpecifiedData_ClearsTheNameCache(t *testing.T) {
	var log []string
	db := &s3Database{db: s3TestInfo{log: &log}, cache: s3TestCache{log: &log}}
	require.NoError(t, db.DeleteSpecifiedData(context.Background(), "minio", []string{"a", "b"}))
	assert.Equal(t, []string{"delete minio a", "delete minio b", "uncache minio a", "uncache minio b"}, log)
}
