package msggateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A peer that keeps the TCP connection open but never reads must not hold the goroutine and the socket forever.
func TestWebSocketConn_PeerThatNeverReadsIsClosed(t *testing.T) {
	conns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			conns <- c
		}
	}))
	defer srv.Close()
	peer, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer peer.Close()

	c := &websocketClientConn{
		readTimeout:  time.Minute,
		writeTimeout: 200 * time.Millisecond,
		conn:         <-conns,
		writer:       make(chan *websocketMessage, 256),
		done:         make(chan struct{}),
	}
	for i := 0; i < 64; i++ {
		require.NoError(t, c.WriteMessage(make([]byte, 1<<20)))
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.loopSend()
	}()

	select {
	case <-stopped:
		assert.Error(t, c.WriteMessage(nil))
	case <-time.After(5 * time.Second):
		t.Fatal("the sending goroutine is stuck in a write")
	}
}
