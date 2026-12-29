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

package auth

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/tokenverify"
	"github.com/stretchr/testify/require"

	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
)

func TestParseTokenErrorDoesNotContainTheToken(t *testing.T) {
	sign := func(secret string, expire time.Duration) string {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, tokenverify.Claims{
			UserID:           "u1",
			RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(expire))},
		}).SignedString([]byte(secret))
		require.NoError(t, err)
		return token
	}
	s := &authServer{config: &Config{Share: config.Share{Secret: "s"}}}
	tests := []struct {
		name  string
		token string
		code  int
	}{
		{"expired", sign("s", -time.Hour), errs.TokenExpiredError},
		{"malformed", "not-a-token", errs.TokenMalformedError},
		{"wrong signature", sign("other", time.Hour), errs.TokenUnknownError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.parseToken(context.Background(), tt.token)
			require.Error(t, err)
			require.NotContains(t, err.Error(), tt.token)
			var codeErr errs.CodeError
			require.ErrorAs(t, errs.Unwrap(err), &codeErr)
			require.Equal(t, tt.code, codeErr.Code())
		})
	}
}
