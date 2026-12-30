package getui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/openimsdk/open-im-server/v3/internal/push/offlinepush/options"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/open-im-server/v3/pkg/common/storage/cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeTokenCache struct {
	cache.ThirdCache
	mu    sync.Mutex
	token string
}

func (c *fakeTokenCache) GetGetuiToken(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token, nil
}

func (c *fakeTokenCache) SetGetuiToken(_ context.Context, token string, _ int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	return nil
}

// fakeGetui accepts only validToken and counts how often every user is pushed to.
type fakeGetui struct {
	mu         sync.Mutex
	validToken string
	newToken   string
	auths      int
	pushes     map[string]int
	batchSizes []int
}

func (g *fakeGetui) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, authURL) {
		g.auths++
		_, _ = w.Write([]byte(`{"code":0,"data":{"token":"` + g.newToken + `","expire_time":"1"}}`))
		return
	}
	if r.Header.Get("token") != g.validToken {
		_, _ = w.Write([]byte(`{"code":10001,"msg":"token expired"}`))
		return
	}
	var req PushReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	if !strings.HasSuffix(r.URL.Path, taskURL) && req.Audience != nil {
		g.batchSizes = append(g.batchSizes, len(req.Audience.Alias))
		for _, userID := range req.Audience.Alias {
			g.pushes[userID]++
		}
	}
	_, _ = w.Write([]byte(`{"code":0,"data":{"taskid":"task"}}`))
}

func pushToFakeGetui(t *testing.T, g *fakeGetui, cachedToken string, users int) error {
	t.Helper()
	g.pushes = make(map[string]int)
	srv := httptest.NewServer(g)
	defer srv.Close()
	conf := &config.Push{}
	conf.GeTui.PushUrl = srv.URL
	userIDs := make([]string, users)
	for i := range userIDs {
		userIDs[i] = strconv.Itoa(i)
	}
	return NewClient(conf, &fakeTokenCache{token: cachedToken}).
		Push(context.Background(), userIDs, "title", "content", &options.Opts{})
}

func TestPush_EveryUserIsPushedToOnce(t *testing.T) {
	for _, users := range []int{1, 2, 999, 1000, 1998, 2500} {
		t.Run(strconv.Itoa(users), func(t *testing.T) {
			g := &fakeGetui{validToken: "ok"}
			require.NoError(t, pushToFakeGetui(t, g, "ok", users))
			assert.Len(t, g.pushes, users)
			for userID, count := range g.pushes {
				require.Equal(t, 1, count, "user %s", userID)
			}
			for _, size := range g.batchSizes {
				assert.LessOrEqual(t, size, 999)
			}
		})
	}
}

func TestPush_ExpiredTokenIsRenewedAndThePushIsSentAgain(t *testing.T) {
	for _, users := range []int{1, 2, 1000} {
		t.Run(strconv.Itoa(users), func(t *testing.T) {
			g := &fakeGetui{validToken: "new", newToken: "new"}
			require.NoError(t, pushToFakeGetui(t, g, "old", users))
			assert.Equal(t, 1, g.auths)
			assert.Len(t, g.pushes, users, "the push is lost although no error is returned")
		})
	}
}

func TestPush_GivesUpWhenTheRenewedTokenIsRejected(t *testing.T) {
	g := &fakeGetui{validToken: "never", newToken: "new"}
	assert.ErrorIs(t, pushToFakeGetui(t, g, "old", 2), ErrTokenExpire)
	assert.Equal(t, 1, g.auths, "the token is renewed once per push")
	assert.Empty(t, g.pushes)
}
