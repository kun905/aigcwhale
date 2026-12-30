package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"time"
)

const (
	launcherMediaTTL         = 30 * time.Minute
	launcherMediaMaxBytes    = 2 << 30
	launcherMediaUserBytes   = 512 << 20
	launcherMediaDeviceBytes = 256 << 20
)

type launcherMediaType struct {
	kind, mime string
	maxBytes   int64
}

var launcherMediaTypes = map[string]launcherMediaType{
	"jpg":  {"image", "image/jpeg", 10 << 20},
	"png":  {"image", "image/png", 10 << 20},
	"webp": {"image", "image/webp", 10 << 20},
	"mp4":  {"video", "video/mp4", 50 << 20},
	"wav":  {"audio", "audio/wav", 10 << 20},
	"mp3":  {"audio", "audio/mpeg", 10 << 20},
}

// One writer and a dedicated private directory per deployment. Track reserved
// bytes before streaming. Filenames contain only a digest of the random token,
// owner identifiers, expiry and a server-chosen suffix. Never persist the URL.
type launcherMediaEntry struct {
	name, ext                   string
	user, device, expires, size int64
	// A provider URL is strictly memory-only. A restart invalidates the
	// receipt; it never turns it into a public local download.
	remoteURL string
}

func (e launcherMediaEntry) pending() bool { return e.name == "" && e.remoteURL == "" }

type launcherMediaStore struct {
	mu       sync.Mutex
	root     *os.Root
	entries  map[string]launcherMediaEntry
	requests map[int64]int
	timer    *time.Timer
}

var launcherMediaName = regexp.MustCompile(`^awm-([a-f0-9]{64})-([1-9][0-9]{0,18})-([1-9][0-9]{0,18})-([1-9][0-9]{0,10})[.]([a-z0-9]+)$`)
var launcherMediaPartial = regexp.MustCompile(`^awm-[a-f0-9]{64}[.]part$`)

func newLauncherMediaStore(dir string) *launcherMediaStore {
	store, err := openLauncherMediaStore(dir)
	if err != nil {
		slog.Warn("launcher video upload disabled: private storage unavailable")
		return nil
	}
	store.timer = time.AfterFunc(time.Minute, store.cleanup)
	return store
}
func openLauncherMediaStore(dir string) (*launcherMediaStore, error) {
	if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir || filepath.Clean(dir) != dir || os.MkdirAll(dir, 0700) != nil {
		return nil, ErrLauncherMediaUnavailable
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0) {
		return nil, ErrLauncherMediaUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	m := &launcherMediaStore{root: root, entries: make(map[string]launcherMediaEntry), requests: make(map[int64]int)}
	if err = m.restore(); err != nil {
		root.Close()
		return nil, err
	}
	return m, nil
}

func (m *launcherMediaStore) restore() error {
	// Verify writability before advertising uploads. The random name also
	// allows a restart to identify incomplete writes and crash leftovers.
	probe, err := launcherSecret()
	if err != nil {
		return err
	}
	name := "awm-" + probe + ".part"
	f, err := m.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if f.Close() != nil || m.root.Remove(name) != nil {
		return ErrLauncherMediaUnavailable
	}
	dir, err := m.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, item := range entries {
		name := item.Name()
		if !item.Type().IsRegular() {
			continue
		}
		if launcherMediaPartial.MatchString(name) {
			if err = m.root.Remove(name); err != nil {
				return err
			}
			continue
		}
		parts := launcherMediaName.FindStringSubmatch(name)
		if parts == nil {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		user, e1 := strconv.ParseInt(parts[2], 10, 64)
		device, e2 := strconv.ParseInt(parts[3], 10, 64)
		expires, e3 := strconv.ParseInt(parts[4], 10, 64)
		format, ok := launcherMediaTypes[parts[5]]
		if e1 != nil || e2 != nil || e3 != nil || !ok || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > format.maxBytes {
			return ErrLauncherMediaUnavailable
		}
		if expires <= now || expires > now+int64(launcherMediaTTL/time.Second) {
			if err = m.root.Remove(name); err != nil {
				return err
			}
			continue
		}
		m.entries[parts[1]] = launcherMediaEntry{name: name, ext: parts[5], user: user, device: device, expires: expires, size: info.Size()}
	}
	return nil
}

// An expired or explicitly revoked entry is unreadable even if the OS
// postpones unlinking an open file. Retry the unlink on the next tick.
func (m *launcherMediaStore) removeLocked(key string, entry launcherMediaEntry) {
	if entry.remoteURL != "" {
		delete(m.entries, key)
		return
	}
	if err := m.root.Remove(entry.name); err == nil || errors.Is(err, os.ErrNotExist) {
		delete(m.entries, key)
	} else {
		entry.expires = 0
		m.entries[key] = entry
	}
}
func (m *launcherMediaStore) cleanup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return
	}
	now := time.Now().Unix()
	for key, entry := range m.entries {
		if !entry.pending() && entry.expires <= now {
			m.removeLocked(key, entry)
		}
	}
	clear(m.requests)
	if m.timer != nil {
		m.timer.Reset(time.Minute)
	}
}
func (s *APIKeyService) StopLauncherMedia() {
	m := s.launcherMedia
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root != nil {
		if m.timer != nil {
			m.timer.Stop()
		}
		_ = m.root.Close()
		m.root = nil
		clear(m.entries)
	}
}

func (m *launcherMediaStore) reserve(key string, entry launcherMediaEntry) (*os.Root, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return nil, ErrLauncherMediaUnavailable
	}
	if _, ok := m.entries[key]; ok {
		return nil, ErrLauncherMediaUnavailable
	}
	var userBytes, deviceBytes, total int64
	var userFiles, deviceFiles, active int
	for _, e := range m.entries {
		total += e.size
		if e.pending() {
			active++
		}
		if e.user == entry.user {
			userBytes += e.size
			userFiles++
		}
		if e.device == entry.device {
			deviceBytes += e.size
			deviceFiles++
		}
	}
	// User IDs are positive. Use negative device IDs for a separate counter.
	if len(m.entries) >= 2048 || active >= 16 || userFiles >= 128 || deviceFiles >= 64 ||
		total+entry.size > launcherMediaMaxBytes || userBytes+entry.size > launcherMediaUserBytes ||
		deviceBytes+entry.size > launcherMediaDeviceBytes || m.requests[entry.user] >= 120 || m.requests[-entry.device] >= 60 {
		return nil, ErrLauncherMediaLimited
	}
	m.requests[entry.user]++
	m.requests[-entry.device]++
	m.entries[key] = entry
	return m.root, nil
}

func (m *launcherMediaStore) put(entry launcherMediaEntry, body io.Reader, recheck func() error) (*LauncherMediaReceipt, error) {
	return m.putWithProvider(entry, body, recheck, nil)
}

func (m *launcherMediaStore) putWithProvider(entry launcherMediaEntry, body io.Reader, recheck func() error, forward func(io.Reader) (string, error)) (*LauncherMediaReceipt, error) {
	token, err := launcherSecret()
	if err != nil {
		return nil, ErrLauncherMediaUnavailable
	}
	key := launcherDigest(token)
	root, err := m.reserve(key, entry)
	if err != nil {
		return nil, err
	}
	partial := "awm-" + key + ".part"
	f, err := root.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		m.mu.Lock()
		delete(m.entries, key)
		m.mu.Unlock()
		return nil, ErrLauncherMediaUnavailable
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if e, ok := m.entries[key]; ok && e.pending() && m.root != nil {
			// Keep an undeletable partial file charged against quotas until
			// the next sweep. It is never eligible for public reads.
			e.name = partial
			m.removeLocked(key, e)
		}
	}()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, digest), io.LimitReader(body, entry.size+1))
	if err != nil || n != entry.size || validateLauncherMedia(f, launcherMediaTypes[entry.ext].mime) != nil {
		return nil, ErrLauncherMediaInput
	}
	if forward != nil {
		// Never forward even one byte before checking size, file format and
		// active device consent. Network I/O must not hold the store lock.
		if err = recheck(); err != nil {
			return nil, err
		}
		entry.remoteURL, err = forward(io.NewSectionReader(f, 0, entry.size))
		if err != nil || !validRHUploadURL(entry.remoteURL) {
			return nil, ErrLauncherMediaUnavailable
		}
	}
	err = f.Close()
	f = nil
	if err != nil {
		return nil, ErrLauncherMediaUnavailable
	}
	if forward != nil && root.Remove(partial) != nil {
		return nil, ErrLauncherMediaUnavailable
	}
	if err = recheck(); err != nil {
		return nil, err
	}
	entry.expires = time.Now().Add(launcherMediaTTL).Unix()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return nil, ErrLauncherMediaUnavailable
	}
	if forward == nil {
		entry.name = fmt.Sprintf("awm-%s-%d-%d-%d.%s", key, entry.user, entry.device, entry.expires, entry.ext)
		if root.Rename(partial, entry.name) != nil {
			return nil, ErrLauncherMediaUnavailable
		}
	}
	m.entries[key] = entry
	return &LauncherMediaReceipt{URL: launcherMediaURL + token, SHA256: hex.EncodeToString(digest.Sum(nil)), ExpiresAt: entry.expires}, nil
}
