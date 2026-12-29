// Copyright © 2026 OpenIM. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/openimsdk/tools/log"
	"github.com/stretchr/testify/require"
)

// captureLogs returns a function that reads everything logged since the call.
func captureLogs(t *testing.T, isSimplify bool) func() string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, log.InitLoggerFromConfig("test", "test", "", "", log.LevelDebug, false, false, dir, 1, 24, "", isSimplify))
	return func() string {
		log.Flush()
		files, err := filepath.Glob(filepath.Join(dir, "test.*"))
		require.NoError(t, err)
		var sb strings.Builder
		for _, file := range files {
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			sb.Write(data)
		}
		return sb.String()
	}
}

func TestGinLoggerMasksSensitiveData(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	const (
		reqBody  = `{"secret":"leak-secret","userID":"visible-user","content":{"text":"leak-text"}}`
		respBody = `{"errCode":0,"data":{"token":"leak-token","expireTimeSeconds":60}}`
	)
	for _, isSimplify := range []bool{false, true} {
		logs := captureLogs(t, isSimplify)
		r := gin.New()
		r.Use(ginLogger())
		var received string
		r.POST("/auth/get_admin_token", func(c *gin.Context) {
			data, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			received = string(data)
			c.String(http.StatusOK, respBody)
		})
		r.GET("/object/a", func(c *gin.Context) {
			c.Redirect(http.StatusFound, "https://visible-host/a?X-Amz-Signature=leak-signature")
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/get_admin_token?token=leak-query", strings.NewReader(reqBody)))
		require.Equal(t, reqBody, received, "the handler must get the original body")
		require.Equal(t, respBody, w.Body.String(), "the client must get the original body")
		require.NotEmpty(t, w.Header().Get("X-HTTP-ID"))

		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/object/a", nil))
		require.Contains(t, w.Header().Get("Location"), "leak-signature")

		got := logs()
		require.NotContains(t, got, "leak-")
		for _, want := range []string{"/auth/get_admin_token", "visible-user", "expireTimeSeconds", "visible-host"} {
			require.Contains(t, got, want)
		}
	}
}
