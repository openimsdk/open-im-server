package msggateway

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lifecycleConn is a connection whose peer has already gone away.
type lifecycleConn struct{}

func (lifecycleConn) ReadMessage() ([]byte, error) { return nil, io.EOF }
func (lifecycleConn) WriteMessage([]byte) error    { return nil }
func (lifecycleConn) Close() error                 { return nil }

func newLifecycleServer(policy int) *WsServer {
	cfg := &Config{}
	cfg.Discovery.Enable = "k8s" // do not look for other gateways
	cfg.Share.MultiLogin.Policy = policy
	return NewWsServer(cfg)
}

func newLifecycleClient(ws *WsServer, userID, connID, token string, platformID int) *Client {
	c := new(Client)
	c.ResetClient(&UserConnContext{
		RemoteAddr: connID,
		ConnID:     connID,
		info: &UserConnContextInfo{
			UserID: userID, Token: token, PlatformID: platformID, SDKType: JsSDK, OperationID: "op",
		},
	}, lifecycleConn{}, ws)
	return c
}

// The register and the unregister event of a connection travel through different channels, so the event loop can see
// them in either order.
func TestConnectionClosedBeforeRegistration_IsNotKeptOnline(t *testing.T) {
	for _, unregisterFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("unregisterFirst=%v", unregisterFirst), func(t *testing.T) {
			ws := newLifecycleServer(constant.DefalutNotKick)
			c := newLifecycleClient(ws, "alice", "c1", "t1", constant.AndroidPlatformID)
			c.close()

			if unregisterFirst {
				ws.unregisterClient(<-ws.unregisterChan)
				ws.registerClient(c)
			} else {
				ws.registerClient(c)
				ws.unregisterClient(<-ws.unregisterChan)
			}

			_, online := ws.GetUserAllCons("alice")
			assert.False(t, online, "a dead connection stays registered forever")
			assert.Zero(t, ws.onlineUserNum.Load())
			assert.Zero(t, ws.onlineUserConnNum.Load())
		})
	}
}

func TestPushToClosedConnection_IsNotReportedAsDelivered(t *testing.T) {
	ws := newLifecycleServer(constant.DefalutNotKick)
	c := newLifecycleClient(ws, "alice", "c1", "t1", constant.AndroidPlatformID)
	ws.registerClient(c)
	c.close() // the unregister event is still queued

	res := NewServer(ws, ws.msgGatewayConfig, nil).pushToUser(context.Background(), "alice",
		&sdkws.MsgData{SendID: "bob", RecvID: "alice", SessionType: constant.SingleChatType})

	assert.False(t, res.OnlinePush, "the offline push would be skipped although nothing was delivered")
}

// Only the event loop reads unregisterChan, and kicking a client happens on the event loop.
func TestKickOnEventLoop_DoesNotBlockWhenUnregisterQueueIsFull(t *testing.T) {
	ws := newLifecycleServer(constant.DefalutNotKick)
	for i := 0; i < cap(ws.unregisterChan); i++ {
		ws.unregisterChan <- newLifecycleClient(ws, "other", fmt.Sprintf("o%d", i), "t", constant.AndroidPlatformID)
	}
	old := newLifecycleClient(ws, "alice", "old", "t1", constant.AndroidPlatformID)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = old.KickOnlineMessage()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("kicking a client blocks the only consumer of unregisterChan")
	}

	// The event is delayed, not lost.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case c := <-ws.unregisterChan:
			if c == old {
				return
			}
		case <-deadline:
			t.Fatal("the kicked client is never unregistered")
		}
	}
}

func TestOnlineUserNum_FollowsKicks(t *testing.T) {
	t.Run("kicked by request", func(t *testing.T) {
		ws := newLifecycleServer(constant.DefalutNotKick)
		c := newLifecycleClient(ws, "alice", "c1", "t1", constant.AndroidPlatformID)
		ws.registerClient(c)
		require.NoError(t, ws.KickUserConn(c))
		ws.unregisterClient(<-ws.unregisterChan)
		assert.Zero(t, ws.onlineUserNum.Load())
		assert.Zero(t, ws.onlineUserConnNum.Load())
	})
	t.Run("two connections", func(t *testing.T) {
		ws := newLifecycleServer(constant.DefalutNotKick)
		c1 := newLifecycleClient(ws, "alice", "c1", "t1", constant.AndroidPlatformID)
		c2 := newLifecycleClient(ws, "alice", "c2", "t2", constant.IOSPlatformID)
		ws.registerClient(c1)
		ws.registerClient(c2)
		assert.EqualValues(t, 1, ws.onlineUserNum.Load())
		assert.EqualValues(t, 2, ws.onlineUserConnNum.Load())
		require.NoError(t, ws.KickUserConn(c1))
		ws.unregisterClient(<-ws.unregisterChan)
		assert.EqualValues(t, 1, ws.onlineUserNum.Load())
		assert.EqualValues(t, 1, ws.onlineUserConnNum.Load())
	})
}
