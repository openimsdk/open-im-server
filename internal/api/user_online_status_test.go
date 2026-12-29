package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/protocol/msggateway"
	"github.com/openimsdk/tools/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// fakeGateway answers GetUsersOnlineStatus with the platforms connected to it.
type fakeGateway struct {
	grpc.ClientConnInterface
	online map[string][]int32
}

func (g *fakeGateway) Invoke(_ context.Context, _ string, args, reply any, _ ...grpc.CallOption) error {
	resp := &msggateway.GetUsersOnlineStatusResp{}
	for _, userID := range args.(*msggateway.GetUsersOnlineStatusReq).UserIDs {
		if len(g.online[userID]) == 0 {
			continue
		}
		res := &msggateway.GetUsersOnlineStatusResp_SuccessResult{UserID: userID, Status: constant.Online}
		for _, platformID := range g.online[userID] {
			res.DetailPlatformStatus = append(res.DetailPlatformStatus, &msggateway.GetUsersOnlineStatusResp_SuccessDetail{PlatformID: platformID})
		}
		resp.SuccessResult = append(resp.SuccessResult, res)
	}
	proto.Merge(reply.(proto.Message), resp)
	return nil
}

type fakeGatewayDiscovery struct {
	discovery.Conn
	conns []grpc.ClientConnInterface
}

func (d *fakeGatewayDiscovery) GetConns(context.Context, string, ...grpc.DialOption) ([]grpc.ClientConnInterface, error) {
	return d.conns, nil
}

func TestGetUsersOnlineStatus_MergesAllGateways(t *testing.T) {
	gin.SetMode(gin.TestMode)
	api := NewUserApi(nil, &fakeGatewayDiscovery{conns: []grpc.ClientConnInterface{
		&fakeGateway{online: map[string][]int32{"alice": {constant.IOSPlatformID}}},
		&fakeGateway{online: map[string][]int32{"alice": {constant.WebPlatformID}, "bob": {constant.AndroidPlatformID}}},
	}}, config.RpcService{})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"userIDs":["alice","bob","carol"]}`))

	api.GetUsersOnlineStatus(c)

	var resp struct {
		ErrCode int `json:"errCode"`
		Data    []struct {
			UserID               string `json:"userID"`
			Status               int32  `json:"status"`
			DetailPlatformStatus []struct {
				PlatformID int32 `json:"platformID"`
			} `json:"detailPlatformStatus"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), w.Body.String())
	require.Zero(t, resp.ErrCode)
	got := make(map[string][]int32)
	status := make(map[string]int32)
	for _, u := range resp.Data {
		status[u.UserID] = u.Status
		for _, d := range u.DetailPlatformStatus {
			got[u.UserID] = append(got[u.UserID], d.PlatformID)
		}
	}
	assert.Equal(t, map[string]int32{"alice": constant.Online, "bob": constant.Online, "carol": constant.Offline}, status)
	assert.ElementsMatch(t, []int32{constant.IOSPlatformID, constant.WebPlatformID}, got["alice"])
	assert.ElementsMatch(t, []int32{constant.AndroidPlatformID}, got["bob"])
}
