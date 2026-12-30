package third

import (
	"context"
	"testing"
	"time"

	"github.com/openimsdk/open-im-server/v3/pkg/authverify"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/controller"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/model"
	"github.com/openimsdk/protocol/third"
	"github.com/openimsdk/tools/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type outdatedDB struct {
	controller.S3Database
	objects  []*model.Object
	uncached []string
}

func (d *outdatedDB) FindExpirationObject(context.Context, string, time.Time, []string, int64) ([]*model.Object, error) {
	return append([]*model.Object(nil), d.objects...), nil
}

func (d *outdatedDB) DeleteSpecifiedData(_ context.Context, _ string, names []string) error {
	for _, name := range names {
		for i, obj := range d.objects {
			if obj.Name == name {
				d.objects = append(d.objects[:i:i], d.objects[i+1:]...)
				break
			}
		}
	}
	return nil
}

func (d *outdatedDB) GetKeyCount(_ context.Context, _ string, key string) (count int64, err error) {
	for _, obj := range d.objects {
		if obj.Key == key {
			count++
		}
	}
	return count, nil
}

func (d *outdatedDB) DelS3Key(_ context.Context, _ string, keys ...string) error {
	d.uncached = append(d.uncached, keys...)
	return nil
}

type outdatedS3 struct {
	s3.Interface
	deleted []string
}

func (s *outdatedS3) DeleteObject(_ context.Context, name string) error {
	s.deleted = append(s.deleted, name)
	return nil
}

// The S3 cache is filled by StatObject, and its keys are object keys.
func TestDeleteOutdatedData_ForgetsTheDeletedObject(t *testing.T) {
	db := &outdatedDB{objects: []*model.Object{
		{Name: "alice/a.png", Key: "openim/data/hash/1"},
		{Name: "bob/b.png", Key: "openim/data/hash/1"},
	}}
	storage := &outdatedS3{}
	srv := &thirdServer{s3dataBase: db, s3: storage, config: &Config{}}

	_, err := srv.DeleteOutdatedData(authverify.WithTempAdmin(context.Background()), &third.DeleteOutdatedDataReq{})

	require.NoError(t, err)
	assert.Equal(t, []string{"openim/data/hash/1"}, storage.deleted)
	assert.Contains(t, db.uncached, "openim/data/hash/1")
	assert.NotContains(t, db.uncached, "alice/a.png")
}
