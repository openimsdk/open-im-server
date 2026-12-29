package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/tools/apiresp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Without etcd there is no etcd client. These handlers used it in a new goroutine, where gin cannot recover the panic,
// so one request of an administrator ended the whole process.
func TestConfigManager_WithoutEtcdReturnsAnError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.AllConfig{}
	cfg.Discovery.Enable = "standalone"
	cm := NewConfigManager(nil, cfg, nil, "")
	for name, handler := range map[string]gin.HandlerFunc{
		"restart":                   cm.Restart,
		"reset_config":              cm.ResetConfig,
		"set_enable_config_manager": cm.SetEnableConfigManager,
		"get_enable_config_manager": cm.GetEnableConfigManager,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/config/"+name, nil)

			require.NotPanics(t, func() { handler(c) })

			var resp apiresp.ApiResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.NotZero(t, resp.ErrCode)
		})
	}
}
