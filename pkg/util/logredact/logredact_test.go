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

package logredact

import (
	"fmt"
	"strings"
	"testing"

	pbauth "github.com/openimsdk/protocol/auth"
	"github.com/openimsdk/protocol/msg"
	"github.com/openimsdk/protocol/sdkws"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestValueMasksCredentialsAndContent(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"list", []*sdkws.MsgData{{Seq: 1, Content: []byte("leak")}}, `[{"content":"***","seq":1}]`},
		{"JSON bytes", []byte(`{"sendID":"u1","content":{"text":"leak"}}`), `{"content":"***","sendID":"u1"}`},
		{"other case", map[string]any{"SecretAccessKey": "leak", "Password": "leak", "Address": "a"}, `{"Address":"a","Password":"***","SecretAccessKey":"***"}`},
		{"JSON inside a string", `{"data":"{\"Password\":\"leak\",\"Port\":1}"}`, `{"data":"{\"Password\":\"***\",\"Port\":1}"}`},
		{"large numbers stay exact", `{"seq":9007199254740993}`, `{"seq":9007199254740993}`},
		{"nothing to hide", `{"errCode":0,"token":"","content":null}`, `{"content":null,"errCode":0,"token":""}`},
		{"not JSON", "leak", `[4 bytes, not JSON]`},
		{"trailing data", `{"a":1} leak`, `[12 bytes, not JSON]`},
		{"empty", "", ""},
		{"not marshalable", make(chan int), "[chan int can not be logged]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Value(tt.in).String()
			require.Equal(t, tt.want, got)
			require.NotContains(t, got, "leak")
			require.NotContains(t, got, "bGVhaw") // base64 of leak
		})
	}
}

func TestValueMasksProtobuf(t *testing.T) {
	data := &sdkws.MsgData{
		SendID: "visible", Content: []byte("leak"), OfflinePushInfo: &sdkws.OfflinePushInfo{Title: "leak", Desc: "leak"},
	}
	tests := []struct {
		name string
		in   proto.Message
	}{
		{"secret", &pbauth.GetAdminTokenReq{Secret: "leak", UserID: "visible"}},
		{"token", &pbauth.GetExistingTokenReq{UserID: "visible"}},
		{"tokens used as map keys", &pbauth.GetExistingTokenResp{TokenStates: map[string]int32{"leak": 1}}},
		{"token list", &pbauth.KickTokensReq{Tokens: []string{"leak", "leak"}}},
		{"message", &msg.SendMsgReq{MsgData: data}},
		{"message in a map and a list", &sdkws.PushMessages{Msgs: map[string]*sdkws.PullMsgs{"visible": {Msgs: []*sdkws.MsgData{data}}}}},
		{"stream packets", &msg.AppendStreamMsgReq{ClientMsgID: "visible", Packets: []string{"leak"}}},
		{"JSON inside a string", &sdkws.UserInfo{UserID: "visible", Ex: `{"password":"leak"}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := proto.Clone(tt.in)
			got := Value(tt.in).String()
			require.NotContains(t, got, "leak")
			if strings.Contains(fmt.Sprint(tt.in), "visible") {
				require.Contains(t, got, "visible")
			}
			require.True(t, proto.Equal(before, tt.in), "the original must not change")
		})
	}
	require.Contains(t, Value(&pbauth.GetAdminTokenResp{Token: "leak", ExpireTimeSeconds: 60}).String(), "expireTimeSeconds:60")
	require.NotPanics(t, func() { _ = Value((*sdkws.MsgData)(nil)).String() })
}

func TestValueDoesNotChangeTheOriginal(t *testing.T) {
	data := &sdkws.MsgData{SendID: "u1", Content: []byte("hello")}
	_ = Value(data).String()
	require.Equal(t, "hello", string(data.Content))

	m := map[string]any{"token": "t"}
	_ = Value(m).String()
	require.Equal(t, "t", m["token"])
}

func TestFormatKeepsShorteningAndMasking(t *testing.T) {
	seqs := make(map[string]int64)
	for i := range 60 {
		seqs[strings.Repeat("c", i+1)] = 1
	}
	long := Value(&sdkws.GetMaxSeqResp{MaxSeqs: seqs}).(value).Format()
	require.Equal(t, "len is 60", long)

	short := Value(&pbauth.GetAdminTokenReq{Secret: "leak"}).(value).Format()
	require.NotContains(t, short.(value).String(), "leak")
}

func TestURI(t *testing.T) {
	require.Equal(t, "/msg/send_msg", URI("/msg/send_msg"))
	require.Equal(t, "/object/a?type=image&width=1", URI("/object/a?type=image&width=1"))
	require.Equal(t, "/msg/append_stream_msg?clientMsgID=1&token=%2A%2A%2A", URI("/msg/append_stream_msg?token=leak&clientMsgID=1"))
	require.Equal(t, "/a?***", URI("/a?token=leak;%zz"))
	require.Equal(t, "https://s3/a?***", WithoutQuery("https://s3/a?X-Amz-Signature=leak"))
}

func BenchmarkMessage(b *testing.B) {
	data := &sdkws.MsgData{SendID: "u1", RecvID: "u2", ClientMsgID: "c", ServerMsgID: "s", Content: []byte(strings.Repeat("x", 200))}
	b.Run("before", func(b *testing.B) {
		for range b.N {
			_ = data.String()
		}
	})
	b.Run("redacted", func(b *testing.B) {
		for range b.N {
			_ = Value(data).String()
		}
	})
}
