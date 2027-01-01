package push

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/internal/push/offlinepush/options"
	"github.com/openimsdk/open-im-server/v3/pkg/rpccache"
	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/protocol/msggateway"
	"github.com/openimsdk/protocol/sdkws"
)

// The recipient is still absent from the presence cache.
type stalePresence struct {
	rpccache.OnlineCache

	cachedSender string
}

func (p stalePresence) GetUsersOnline(_ context.Context, ids []string) (online, offline []string, err error) {
	for _, id := range ids {
		if id == p.cachedSender {
			online = append(online, id)
		} else {
			offline = append(offline, id)
		}
	}
	return online, offline, nil
}

type testGateway struct {
	emptyOnlinePusher

	batches   [][]string
	mobile    []string
	delivered []string
	err       error
}

func (g *testGateway) GetConnsAndOnlinePush(
	_ context.Context, _ *sdkws.MsgData, ids []string,
) ([]*msggateway.SingleMsgToUserResults, error) {
	g.batches = append(g.batches, slices.Clone(ids))
	if g.err != nil {
		return nil, g.err
	}
	var results []*msggateway.SingleMsgToUserResults
	for _, id := range ids {
		online := slices.Contains(g.mobile, id)
		if online {
			g.delivered = append(g.delivered, id)
		}
		results = append(results, &msggateway.SingleMsgToUserResults{UserID: id, OnlinePush: online})
	}
	return results, nil
}

type testOfflinePusher struct {
	recipients []string
}

func (p *testOfflinePusher) Push(_ context.Context, ids []string, _, _ string, _ *options.Opts) error {
	p.recipients = append(p.recipients, ids...)
	return nil
}

func TestPush2UserBeforePresenceUpdate(t *testing.T) {
	for _, tt := range []struct {
		name                  string
		mobile                []string
		cachedSender          string
		gatewayErr            error
		wantLive, wantOffline []string
	}{
		{name: "receiver connected on mobile", mobile: []string{"bob"}, wantLive: []string{"bob"}},
		{
			name: "sender already cached", cachedSender: "alice",
			mobile: []string{"alice", "bob"}, wantLive: []string{"bob", "alice"},
		},
		{
			name: "only sender connected", mobile: []string{"alice"},
			wantLive: []string{"alice"}, wantOffline: []string{"bob"},
		},
		{name: "both offline", wantOffline: []string{"bob"}},
		{
			name:       "gateway discovery failed while offline",
			gatewayErr: errors.New("discovery failed"), wantOffline: []string{"bob"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := &testGateway{mobile: tt.mobile, err: tt.gatewayErr}
			offline := &testOfflinePusher{}
			h := ConsumerHandler{
				config:        &Config{},
				onlineCache:   stalePresence{cachedSender: tt.cachedSender},
				onlinePusher:  gateway,
				offlinePusher: offline,
			}
			msg := &sdkws.MsgData{
				SessionType: constant.SingleChatType,
				ContentType: constant.Text,
				SendID:      "alice",
				RecvID:      "bob",
				Options:     map[string]bool{constant.IsOfflinePush: true},
			}

			require.NoError(t, h.Push2User(t.Context(), []string{msg.RecvID, msg.SendID}, msg))
			require.Equal(t, [][]string{{"bob", "alice"}}, gateway.batches)
			require.Equal(t, tt.wantLive, gateway.delivered)
			require.Equal(t, tt.wantOffline, offline.recipients)
		})
	}
}

func TestDirectPushPropagatesGatewayErrorForCachedSender(t *testing.T) {
	discoveryErr := errors.New("discovery failed")
	h := ConsumerHandler{
		onlineCache:  stalePresence{cachedSender: "alice"},
		onlinePusher: &testGateway{err: discoveryErr},
	}
	msg := &sdkws.MsgData{SessionType: constant.SingleChatType}
	_, err := h.GetConnsAndOnlinePush(t.Context(), msg, []string{"bob", "alice"})
	require.ErrorIs(t, err, discoveryErr)
}

func TestOnlineCacheFiltersGroupAndNotificationTargets(t *testing.T) {
	for _, sessionType := range []int32{constant.ReadGroupChatType, constant.NotificationChatType} {
		gateway := &testGateway{mobile: []string{"bob"}}
		h := ConsumerHandler{onlineCache: stalePresence{}, onlinePusher: gateway}
		msg := &sdkws.MsgData{SessionType: sessionType}

		results, err := h.GetConnsAndOnlinePush(t.Context(), msg, []string{"bob"})
		require.NoError(t, err)
		require.Empty(t, gateway.batches)
		require.Len(t, results, 1)
		require.Equal(t, "bob", results[0].UserID)
		require.False(t, results[0].OnlinePush)
	}
}
