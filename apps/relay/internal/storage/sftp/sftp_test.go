package sftp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	files "github.com/pkg/sftp"
	"github.com/qiniu-kit/xfer/apps/relay/internal/config"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// A real loopback SSH handshake and SFTP subsystem; no shell/exec is accepted.
type fixture struct {
	Config     config.Storage `json:"config"`
	WrongKey   string         `json:"wrongKey"`
	WrongHosts string         `json:"wrongHosts"`
	Pause      string         `json:"pause"`
	Trace      string         `json:"trace"`
	Agent      string         `json:"agent"`
	done       chan struct{}
}

func newFixture(t *testing.T, root string) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	key := func(name string) (ssh.Signer, ed25519.PrivateKey, string) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKey(priv, "xfer isolated test")
		if err != nil {
			t.Fatal(err)
		}
		return signer, priv, write(name, pem.EncodeToMemory(block))
	}
	host, _, _ := key("host.pem")
	authorized, priv, identity := key("identity.pem")
	wrong, _, wrongKey := key("wrong.pem")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(root, "relay")
	if err := os.Mkdir(relay, 0700); err != nil {
		t.Fatal(err)
	}
	f := &fixture{Config: config.Storage{Type: "sftp", Address: l.Addr().String(), User: "relay-test", Root: relay, IdentityFile: identity}, WrongKey: wrongKey, Pause: filepath.Join(root, "pause"), Trace: filepath.Join(root, "trace"), Agent: filepath.Join(root, "agent.sock"), done: make(chan struct{})}
	f.Config.KnownHosts = write("known_hosts", []byte(knownhosts.Line([]string{l.Addr().String()}, host.PublicKey())+"\n"))
	f.WrongHosts = write("wrong_hosts", []byte(knownhosts.Line([]string{l.Addr().String()}, wrong.PublicKey())+"\n"))
	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() == f.Config.User && bytes.Equal(key.Marshal(), authorized.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unauthorized test key")
	}}
	serverConfig.AddHostKey(host)
	var mu sync.Mutex
	var connections []net.Conn
	t.Cleanup(func() {
		close(f.done)
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range connections {
			c.Close()
		}
	})
	trace := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		file, err := os.OpenFile(f.Trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			fmt.Fprintln(file, line)
			file.Close()
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			connections = append(connections, c)
			mu.Unlock()
			go func() {
				defer c.Close()
				_, channels, requests, err := ssh.NewServerConn(c, serverConfig)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for ch := range channels {
					if ch.ChannelType() != "session" {
						ch.Reject(ssh.UnknownChannelType, "SFTP only")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer channel.Close()
						for req := range requests {
							var subsystem struct{ Name string }
							if req.Type != "subsystem" || ssh.Unmarshal(req.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
								trace("rejected " + req.Type)
								req.Reply(false, nil)
								continue
							}
							trace("subsystem sftp")
							req.Reply(true, nil)
							server, err := files.NewServer(&pausedChannel{Channel: channel, pause: f.Pause, done: f.done})
							if err == nil {
								server.Serve()
								server.Close()
							}
							return
						}
					}()
				}
			}()
		}
	}()
	agentDir, err := os.MkdirTemp("", "xfer-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(agentDir) })
	f.Agent = filepath.Join(agentDir, "socket")
	agentListener, err := net.Listen("unix", f.Agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agentListener.Close() })
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := agentListener.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); agent.ServeAgent(keyring, c) }()
		}
	}()
	return f
}

type pausedChannel struct {
	ssh.Channel
	pause string
	done  <-chan struct{}
}

func (c *pausedChannel) Write(p []byte) (int, error) {
	for {
		if _, err := os.Stat(c.pause); os.IsNotExist(err) {
			break
		}
		select {
		case <-c.done:
			return 0, io.ErrClosedPipe
		case <-time.After(10 * time.Millisecond):
		}
	}
	return c.Channel.Write(p)
}

func TestFixtureServer(t *testing.T) {
	root := os.Getenv("XFER_SFTP_FIXTURE_ROOT")
	if root == "" {
		t.Skip("only used by the real CLI integration script")
	}
	f := newFixture(t, root)
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "fixture.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	// The CLI integration harness owns the lifetime of this isolated process.
	select {}
}

func manifest(key string, data []byte) domain.Manifest {
	return domain.Manifest{SchemaVersion: 1, Kind: "file", StorageKey: key, Size: int64(len(data)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
}

func TestSFTPAgentIdentityAndPaths(t *testing.T) {
	f := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", f.Agent)
	cfg := f.Config
	cfg.IdentityFile = ""
	s, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal("agent-only handshake failed", err)
	}
	defer s.Close()
	data := []byte("real SSH agent and SFTP content\n")
	if _, err := s.Put(context.Background(), "hello", bytes.NewReader(data), manifest("hello", data), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	r, _, err := s.Get(context.Background(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("payload %q %v", got, err)
	}
	cfg = f.Config
	cfg.KnownHosts = f.WrongHosts
	if _, err := Open(context.Background(), cfg); domain.Code(err) != domain.AuthFailed {
		t.Fatalf("wrong fingerprint: %v", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	cfg = f.Config
	cfg.IdentityFile = f.WrongKey
	if _, err := Open(context.Background(), cfg); domain.Code(err) != domain.AuthFailed {
		t.Fatalf("wrong identity: %v", err)
	}
	if _, err := s.Put(context.Background(), "../escape", bytes.NewReader(data), manifest("../escape", data), domain.PutOptions{}); domain.Code(err) != domain.InvalidPath {
		t.Fatalf("traversal: %v", err)
	}
	if err := os.Symlink(filepath.Join(s.object("hello"), "payload"), filepath.Join(s.object("hello"), "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.object("hello"), "payload")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.WrongKey, filepath.Join(s.object("hello"), "payload")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(context.Background(), "hello"); domain.Code(err) != domain.InvalidPath {
		t.Fatalf("payload symlink: %v", err)
	}
	rootLink := filepath.Join(filepath.Dir(f.Config.Root), "root-link")
	if err := os.Symlink(f.Config.Root, rootLink); err != nil {
		t.Fatal(err)
	}
	cfg = f.Config
	cfg.Root = rootLink
	if _, err := Open(context.Background(), cfg); domain.Code(err) != domain.InvalidPath {
		t.Fatalf("root symlink: %v", err)
	}
}

type firstRead struct {
	io.Reader
	once   sync.Once
	action func()
}

func (r *firstRead) Read(p []byte) (int, error) { r.once.Do(r.action); return r.Reader.Read(p) }

func TestSFTPCancelRetryAndConcurrentPublish(t *testing.T) {
	f := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	s, err := Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.Close()
	s, err = Open(ctx, f.Config)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("cancel"), 16384)
	reader := &firstRead{Reader: bytes.NewReader(data), action: func() { os.WriteFile(f.Pause, []byte("pause"), 0600); time.AfterFunc(50*time.Millisecond, cancel) }}
	_, err = s.Put(ctx, "retry", reader, manifest("retry", data), domain.PutOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upload returned %v", err)
	}
	s.Close()
	os.Remove(f.Pause)
	if _, err := os.Stat(s.object("retry")); !os.IsNotExist(err) {
		t.Fatalf("partial object published: %v", err)
	}
	s, err = Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Put(context.Background(), "retry", bytes.NewReader(data), manifest("retry", data), domain.PutOptions{}); err != nil {
		t.Fatal("retry failed", err)
	}
	bad := manifest("bad", data)
	bad.Digest = manifest("bad", []byte("different")).Digest
	if _, err := s.Put(context.Background(), "bad", bytes.NewReader(data), bad, domain.PutOptions{}); domain.Code(err) != domain.ChecksumMismatch {
		t.Fatal("checksum rejection", err)
	}
	if _, err := os.Stat(s.object("bad")); !os.IsNotExist(err) {
		t.Fatal("checksum failure published")
	}
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func(i int) {
			c, err := Open(context.Background(), f.Config)
			if err != nil {
				results <- err
				return
			}
			defer c.Close()
			payload := []byte(fmt.Sprintf("writer %d", i))
			r := &firstRead{Reader: bytes.NewReader(payload), action: func() { ready <- struct{}{}; <-release }}
			_, err = c.Put(context.Background(), "race", r, manifest("race", payload), domain.PutOptions{})
			results <- err
		}(i)
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent staging did not finish")
		}
	}
	if _, err := os.Stat(s.object("race")); !os.IsNotExist(err) {
		t.Fatal("object visible before publication")
	}
	close(release)
	success, conflicts := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			success++
		} else if domain.Code(err) == domain.Conflict {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflicts)
	}
	r, info, err := s.Get(context.Background(), "race")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if manifest("race", got).Digest != info.Manifest.Digest {
		t.Fatal("concurrent publish mixed manifest and payload")
	}
}

func TestSFTPFileKeyAfterUnrelatedAgentKey(t *testing.T) {
	f := newFixture(t, t.TempDir())
	other := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", other.Agent)
	s, err := Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal("file key was not tried after the unrelated agent key", err)
	}
	s.Close()
}

func TestSFTPRawFileAndLegacyRead(t *testing.T) {
	f := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	s, err := Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := []byte("usable without xfer\n")
	if _, err := s.Put(context.Background(), "hello.txt", bytes.NewReader(data), manifest("hello.txt", data), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(f.Config.Root, "hello.txt")
	got, err := os.ReadFile(raw)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("raw server file: %q %v", got, err)
	}
	info, _ := os.Stat(raw)
	if info.Mode().Perm() != 0600 {
		t.Fatal("raw file permissions", info.Mode())
	}
	if _, err := s.Put(context.Background(), "hello.txt", bytes.NewReader(data), manifest("hello.txt", data), domain.PutOptions{}); domain.Code(err) != domain.Conflict {
		t.Fatal("existing raw name", err)
	}
	for _, key := range []string{"objects", ".hidden"} {
		if _, err := s.Put(context.Background(), key, bytes.NewReader(data), manifest(key, data), domain.PutOptions{}); domain.Code(err) != domain.InvalidPath {
			t.Fatal("reserved filename", key, err)
		}
	}
	if err := os.Remove(raw); err != nil {
		t.Fatal(err)
	}
	// The retained manifest/payload directory is exactly the pre-change layout.
	r, m, err := s.Get(context.Background(), "hello.txt")
	if err != nil {
		t.Fatal("legacy read", err)
	}
	got, err = io.ReadAll(r)
	r.Close()
	if err != nil || !bytes.Equal(got, data) || m.Manifest.Digest != manifest("hello.txt", got).Digest {
		t.Fatal("legacy content", err)
	}
	if err := os.WriteFile(raw, []byte("foreign file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(context.Background(), "hello.txt", bytes.NewReader(data), manifest("hello.txt", data), domain.PutOptions{}); domain.Code(err) != domain.Conflict {
		t.Fatal("unmanaged file overwritten", err)
	}
	got, _ = os.ReadFile(raw)
	if string(got) != "foreign file" {
		t.Fatal("unmanaged file changed")
	}
}

func TestSFTPStalledUploadTimeout(t *testing.T) {
	f := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	s, err := Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := bytes.Repeat([]byte("timeout"), 16384)
	r := &firstRead{Reader: bytes.NewReader(data), action: func() { os.WriteFile(f.Pause, []byte("pause"), 0600) }}
	start := time.Now()
	_, err = s.Put(context.Background(), "timeout", r, manifest("timeout", data), domain.PutOptions{})
	if err == nil || time.Since(start) < 25*time.Second || time.Since(start) > 40*time.Second {
		t.Fatalf("stalled timeout: %v after %v", err, time.Since(start))
	}
	if _, err := os.Stat(s.object("timeout")); !os.IsNotExist(err) {
		t.Fatal("timeout published a partial object")
	}
}

func TestIdleTimeoutRenewsDuringActiveTransfer(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	c := &idleConn{Conn: client, timeout: 200 * time.Millisecond}
	go func() {
		for range 6 {
			time.Sleep(50 * time.Millisecond)
			if _, err := server.Write([]byte("x")); err != nil {
				return
			}
		}
	}()
	var data [6]byte
	if n, err := io.ReadFull(c, data[:]); err != nil || n != len(data) {
		t.Fatalf("active stream timed out: %d %v", n, err)
	}
}

func TestSFTPRetryValidatesRetainedPayload(t *testing.T) {
	for _, kind := range []string{"intact", "same-size-tamper", "truncated", "appended", "symlink", "directory", "missing", "manifest-size"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, t.TempDir())
			t.Setenv("SSH_AUTH_SOCK", "")
			s, err := Open(context.Background(), f.Config)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			data := []byte("original verified bytes\n")
			m := manifest("retry.txt", data)
			put := func() error {
				_, err := s.Put(context.Background(), m.StorageKey, bytes.NewReader(data), m, domain.PutOptions{})
				return err
			}
			if err := put(); err != nil {
				t.Fatal(err)
			}
			raw := filepath.Join(f.Config.Root, m.StorageKey)
			payload := filepath.Join(s.object(m.StorageKey), "payload")
			manifestPath := filepath.Join(s.object(m.StorageKey), "manifest.json")
			originalManifest, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(raw); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(filepath.Dir(f.Config.Root), "outside.txt")
			if err := os.WriteFile(outside, data, 0600); err != nil {
				t.Fatal(err)
			}
			var changeErr error
			want := domain.ChecksumMismatch
			switch kind {
			case "intact":
				want = ""
			case "same-size-tamper":
				changeErr = os.WriteFile(payload, bytes.Repeat([]byte("x"), len(data)), 0600)
			case "truncated":
				changeErr = os.WriteFile(payload, data[:len(data)-1], 0600)
			case "appended":
				changeErr = os.WriteFile(payload, append(bytes.Clone(data), 'x'), 0600)
			case "symlink", "directory", "missing":
				if err := os.Remove(payload); err != nil {
					t.Fatal(err)
				}
				want = domain.InvalidPath
				if kind == "symlink" {
					changeErr = os.Symlink(outside, payload)
				} else if kind == "directory" {
					changeErr = os.Mkdir(payload, 0700)
				} else {
					want = domain.NotFound
				}
			case "manifest-size":
				bad := m
				bad.Size++
				encoded, _ := json.Marshal(bad)
				changeErr = os.WriteFile(manifestPath, encoded, 0600)
			}
			if changeErr != nil {
				t.Fatal(changeErr)
			}
			retainedManifest, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := put(); domain.Code(err) != want {
				t.Fatalf("retry: got %v, want %s", err, want)
			}
			if kind != "intact" {
				if _, err := os.Lstat(raw); !os.IsNotExist(err) {
					t.Fatalf("invalid payload published: %v", err)
				}
				got, err := os.ReadFile(manifestPath)
				if err != nil || !bytes.Equal(got, retainedManifest) {
					t.Fatalf("retained manifest changed: %v", err)
				}
				if kind != "missing" {
					if err := os.Remove(payload); err != nil {
						t.Fatal("retained payload removed", err)
					}
				}
				if err := os.WriteFile(payload, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(manifestPath, originalManifest, 0600); err != nil {
					t.Fatal(err)
				}
				if err := put(); err != nil {
					t.Fatal("repaired legacy recovery", err)
				}
			}
			got, err := os.ReadFile(raw)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("recovery content: %q %v", got, err)
			}
			got, err = os.ReadFile(outside)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("outside file changed", err)
			}
		})
	}
}

func TestSFTPPublishConflictRetainsRecoverableObject(t *testing.T) {
	f := newFixture(t, t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	s, err := Open(context.Background(), f.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := []byte("complete staged bytes\n")
	m := manifest("conflict.txt", data)
	raw := filepath.Join(f.Config.Root, m.StorageKey)
	r := &firstRead{Reader: bytes.NewReader(data), action: func() {
		if err := os.WriteFile(raw, []byte("foreign file\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err := s.Put(context.Background(), m.StorageKey, r, m, domain.PutOptions{}); domain.Code(err) != domain.Conflict {
		t.Fatal("expected publication conflict", err)
	}
	got, err := os.ReadFile(raw)
	if err != nil || string(got) != "foreign file\n" {
		t.Fatal("foreign file changed", err)
	}
	legacy, _, err := s.Get(context.Background(), m.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err = io.ReadAll(legacy)
	legacy.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("legacy object lost", err)
	}
	if err := os.Remove(raw); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := s.Put(context.Background(), m.StorageKey, bytes.NewReader(data), m, domain.PutOptions{})
			results <- err
		}()
	}
	close(start)
	success, conflicts := 0, 0
	for range 2 {
		if err := <-results; err == nil {
			success++
		} else if domain.Code(err) == domain.Conflict {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("recovery success=%d conflicts=%d", success, conflicts)
	}
	got, err = os.ReadFile(raw)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("recovered raw bytes", err)
	}
}
