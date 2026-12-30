package service

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLauncherMediaRecoveryExpiry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	m, err := openLauncherMediaStore(dir)
	require.NoError(t, err)
	s := &APIKeyService{launcherMedia: m}
	t.Cleanup(s.StopLauncherMedia)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))))
	entry := launcherMediaEntry{user: 1, device: 39, size: int64(buf.Len()), ext: "png"}
	_, err = m.put(entry, bytes.NewReader(buf.Bytes()), func() error { return ErrLauncherDenied })
	require.ErrorIs(t, err, ErrLauncherDenied)
	require.Empty(t, m.entries)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
	receipt, err := m.put(entry, bytes.NewReader(buf.Bytes()), func() error { return nil })
	require.NoError(t, err)
	token := strings.TrimPrefix(receipt.URL, launcherMediaURL)
	key := launcherDigest(token)
	require.NotContains(t, m.entries[key].name, token)
	in := &RHVideoInput{payload: rhVideoPayload{FirstFrame: receipt.URL}}
	require.True(t, m.allowed(in, 1, 39))
	require.False(t, m.allowed(in, 2, 39))
	require.False(t, m.allowed(in, 1, 40))
	s.StopLauncherMedia()
	orphan := filepath.Join(dir, "awm-"+strings.Repeat("a", 64)+".part")
	expired := filepath.Join(dir, "awm-"+strings.Repeat("b", 64)+"-1-39-1234567890.jpg")
	unrelated := filepath.Join(dir, "other.part")
	for _, file := range []string{orphan, expired, unrelated} {
		require.NoError(t, os.WriteFile(file, []byte("fixture"), 0600))
	}
	restored, err := openLauncherMediaStore(dir)
	require.NoError(t, err)
	s.launcherMedia = restored
	require.NoFileExists(t, orphan)
	require.NoFileExists(t, expired)
	require.FileExists(t, unrelated)
	file, mime := s.OpenLauncherVideoMedia(token)
	require.NotNil(t, file)
	require.Equal(t, "image/png", mime)
	require.NoError(t, file.Close())
	stored := restored.entries[key]
	stored.expires = time.Now().Unix() - 1
	restored.entries[key] = stored
	require.False(t, restored.allowed(in, 1, 39))
	file, _ = s.OpenLauncherVideoMedia(token)
	require.Nil(t, file)
	restored.cleanup()
	require.Empty(t, restored.entries)
	require.NoFileExists(t, filepath.Join(dir, stored.name))
	require.FileExists(t, unrelated)
}

func TestLauncherMediaLimits(t *testing.T) {
	_, err := openLauncherMediaStore("relative")
	require.ErrorIs(t, err, ErrLauncherMediaUnavailable)
	m, err := openLauncherMediaStore(filepath.Join(t.TempDir(), "private"))
	require.NoError(t, err)
	s := &APIKeyService{launcherMedia: m}
	t.Cleanup(s.StopLauncherMedia)
	entry := launcherMediaEntry{user: 1, device: 39, size: 1}
	reject := func() {
		_, err := m.reserve("new", entry)
		require.ErrorIs(t, err, ErrLauncherMediaLimited)
		require.NotContains(t, m.entries, "new")
	}
	for _, e := range []launcherMediaEntry{
		{user: 1, device: 39, size: launcherMediaDeviceBytes},
		{user: 1, device: 40, size: launcherMediaUserBytes},
		{user: 2, device: 41, size: launcherMediaMaxBytes},
	} {
		m.entries["in-flight"] = e
		reject()
	}
	clear(m.entries)
	m.requests[-entry.device] = 60
	reject()
	m.cleanup()
	m.requests[entry.user] = 120
	reject()
	m.cleanup()
	_, err = m.reserve("new", entry)
	require.NoError(t, err)
}
