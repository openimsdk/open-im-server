package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/openimsdk/open-im-server/v3/pkg/common/config"
	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/tools/tokenverify"
	"github.com/stretchr/testify/require"
)

const kickTestSecret = "test-only"

// issuedTokens returns n valid tokens, the oldest one first.
func issuedTokens(t *testing.T, platformID, n int) []string {
	t.Helper()
	tokens := make([]string, n)
	for i := range tokens {
		claims := tokenverify.BuildClaims("alice", platformID, 90)
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(-time.Duration(n-i) * time.Hour))
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(kickTestSecret))
		require.NoError(t, err)
		tokens[i] = token
	}
	return tokens
}

func normalTokens(tokens []string) map[string]int {
	m := make(map[string]int, len(tokens))
	for _, token := range tokens {
		m[token] = constant.NormalToken
	}
	return m
}

// The tokens come from a map, so the order is random: repeat to make a wrong choice visible.
func TestCheckToken_KicksTheOldestTokens(t *testing.T) {
	const web, android = constant.WebPlatformID, constant.AndroidPlatformID
	for _, tc := range []struct {
		name       string
		policy     int
		platformID int
		tokens     int
		kicked     int
	}{
		{"limit reached, login on the same platform", constant.DefalutNotKick, android, 3, 1},
		{"limit exceeded", constant.DefalutNotKick, android, 5, 3},
		{"below the limit", constant.DefalutNotKick, android, 2, 0},
		{"login on another platform keeps the newest", constant.AllLoginButSameTermKick, web, 4, 3},
		{"login on another class keeps the newest", constant.AllLoginButSameClassKick, web, 4, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := NewAuthDatabase(nil, kickTestSecret, 90, config.MultiLogin{Policy: tc.policy, MaxNumOneEnd: 3}, nil).(*authDatabase)
			tokens := issuedTokens(t, android, tc.tokens)
			for i := 0; i < 30; i++ {
				_, kick, _, err := db.checkToken(context.Background(), map[int]map[string]int{android: normalTokens(tokens)}, tc.platformID)
				require.NoError(t, err)
				require.ElementsMatch(t, tokens[:tc.kicked], kick[android], fmt.Sprintf("round %d", i))
			}
		})
	}
}
