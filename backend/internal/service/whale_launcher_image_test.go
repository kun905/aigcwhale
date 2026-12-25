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

func TestLauncherImagePolicy(t *testing.T) {
	cfg := config.LauncherImageConfig{GroupID: 14, Models: "gpt-image-2, gpt-image-2.5-sunburst,gpt-image-2.5-flare,gpt-image-2"}
	require.Equal(t, []string{"gpt-image-2", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare"}, launcherImageModels(cfg))
	for _, gid := range []int64{0, -1, 3, 6, 25} {
		bad := cfg
		bad.GroupID = gid
		require.Empty(t, launcherImageModels(bad))
	}
	for _, models := range []string{"", "*", "gpt-image-2,unknown", "gpt-5.4"} {
		bad := cfg
		bad.Models = models
		require.Empty(t, launcherImageModels(bad))
	}
	svc := APIKeyService{cfg: &config.Config{LauncherImage: cfg}}
	ctx := context.Background()
	group := Group{ID: 14, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformOpenAI, AllowImageGeneration: true}
	u := User{ID: 7, RestrictPublicGroups: true}
	require.False(t, svc.imageGroupAllowed(ctx, &u, &group))
	u.AllowedGroups = []int64{14}
	require.True(t, svc.imageGroupAllowed(ctx, &u, &group))
	for _, change := range []func(*Group){
		func(g *Group) { g.ID = 20 },
		func(g *Group) { g.Platform = PlatformGrok },
		func(g *Group) { g.Status = "inactive" },
		func(g *Group) { g.SubscriptionType = SubscriptionTypeSubscription },
		func(g *Group) { g.AllowImageGeneration = false },
	} {
		copy := group
		change(&copy)
		require.False(t, svc.imageGroupAllowed(ctx, &u, &copy))
	}
}

func TestLauncherImageScopeAndBridge(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	svc := APIKeyService{cfg: cfg}
	subject := imageTokenSubject(1, LauncherImageBinding{KeyID: 2, Epoch: 3})
	expires := time.Now().Add(launcherAccessTTL)
	value := svc.signLauncher("image", subject, expires)
	for _, wrong := range []string{"access", "pair"} {
		_, _, err := svc.verifyLauncher(wrong, value, launcherAccessTTL)
		require.ErrorIs(t, err, ErrLauncherDenied)
	}
	_, _, err := svc.verifyLauncher("image", svc.signLauncher("image", subject, time.Now().Add(-time.Minute)), launcherAccessTTL)
	require.ErrorIs(t, err, ErrLauncherDenied)
	_, _, err = svc.verifyLauncher("image", svc.signLauncher("image", subject, expires.Add(time.Hour)), launcherAccessTTL)
	require.ErrorIs(t, err, ErrLauncherDenied)
	cfg.Gateway.CodexImageGenerationBridgeEnabled = true
	gw := OpenAIGatewayService{cfg: cfg}
	account := Account{Platform: PlatformOpenAI}
	require.True(t, gw.isCodexImageGenerationBridgeEnabled(ctx, &account, &APIKey{}))
	require.False(t, gw.isCodexImageGenerationBridgeEnabled(ctx, &account, &APIKey{LauncherImageExclusive: true}))
	mcp := []byte(`{"tools":[{"type":"namespace","name":"mcp__ai_whale_image","tools":[{"type":"function","name":"generate_image"}]}]}`)
	require.False(t, IsExplicitImageGenerationIntentValidated("/v1/responses", "gpt-5.4", mcp))
	require.True(t, IsExplicitImageGenerationIntentValidated("/v1/responses", "gpt-5.4", []byte(`{"tools":[{"type":"image_generation"}]}`)))
}

func TestLauncherImageModerationLogRetainsOnlyDecision(t *testing.T) {
	svc := &ContentModerationService{}
	for _, path := range []string{"/v1/images/generations/local", "/v1/images/edits/local", "/v1/images/edits"} {
		entry := svc.buildLog(ContentModerationCheckInput{Endpoint: path}, &ContentModerationConfig{}, "block", true, "category", 1, nil, "private", nil, nil, "sensitive")
		require.True(t, entry.Flagged)
		require.Equal(t, "block", entry.Action)
		if path == "/v1/images/edits" {
			require.Equal(t, "private", entry.InputExcerpt)
			require.Equal(t, "sensitive", entry.Error)
		} else {
			require.Empty(t, entry.InputExcerpt)
			require.Empty(t, entry.Error)
		}
	}
}
