//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestLauncherSignedScopesAndExpiry(t *testing.T) {
	s := &APIKeyService{cfg: &config.Config{}}
	s.cfg.JWT.Secret = strings.Repeat("signing-test-only-", 3)
	secret, e := launcherSecret()
	require.NoError(t, e)
	hash := launcherDigest(secret)
	ticket := s.signLauncher("pair", hash, time.Now().Add(launcherPairTTL))
	require.NotContains(t, ticket, secret)
	id, _, e := s.verifyLauncher("pair", ticket, launcherPairTTL)
	require.NoError(t, e)
	require.Equal(t, hash, id)
	require.Len(t, launcherCode(ticket), 9)
	for _, bad := range []string{
		ticket + "!", ticket[:64], s.signLauncher("pair", hash, time.Now().Add(-time.Second)),
		s.signLauncher("pair", hash, time.Now().Add(time.Hour)),
		s.signLauncher("access", hash, time.Now().Add(launcherPairTTL)),
	} {
		_, _, err := s.verifyLauncher("pair", bad, launcherPairTTL)
		require.ErrorIs(t, err, ErrLauncherDenied)
	}
	for _, marker := range []string{launcherBillingPrefix + secret, launcherSessionPrefix + secret} {
		_, err := s.GetByKey(context.Background(), marker)
		require.ErrorIs(t, err, ErrAPIKeyNotFound)
	}
}
