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

package startrpc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pbauth "github.com/openimsdk/protocol/auth"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/openimsdk/tools/log"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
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

func TestRPCLoggersMaskSensitiveData(t *testing.T) {
	ctx := context.Background()
	info := &grpc.UnaryServerInfo{FullMethod: "/visible.Method"}
	req := &msg.SendMsgReq{MsgData: &sdkws.MsgData{SendID: "visible-user", Content: []byte("leak-text")}}
	resp := &pbauth.GetAdminTokenResp{Token: "leak-token", ExpireTimeSeconds: 60}
	callErr := errors.New("visible-error")

	for _, isSimplify := range []bool{false, true} {
		logs := captureLogs(t, isSimplify)

		got, err := logServerCall(ctx, req, info, func(_ context.Context, r any) (any, error) {
			require.Same(t, req, r)
			return resp, nil
		})
		require.NoError(t, err)
		require.Same(t, resp, got)
		_, err = logServerCall(ctx, req, info, func(context.Context, any) (any, error) { return nil, callErr })
		require.Same(t, callErr, err)

		for _, want := range []error{nil, callErr} {
			err = logClientCall(ctx, info.FullMethod, req, resp, nil, func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error { return want })
			require.Equal(t, want, err)
		}

		_, err = captureServerPanic(ctx, req, info, func(context.Context, any) (any, error) { panic("visible-panic") })
		require.Error(t, err)

		require.Equal(t, "leak-text", string(req.MsgData.Content))
		require.Equal(t, "leak-token", resp.Token)
		text := logs()
		require.NotContains(t, text, "leak-")
		for _, want := range []string{"visible.Method", "visible-user", "visible-error", "visible-panic", "expireTimeSeconds"} {
			require.Contains(t, text, want)
		}
	}
}
