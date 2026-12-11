package sftp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	files "github.com/pkg/sftp"
	"github.com/qiniu-kit/xfer/apps/relay/internal/artifact"
	"github.com/qiniu-kit/xfer/apps/relay/internal/config"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

type Store struct {
	client *files.Client
	conn   net.Conn
	root   string
	stop   func() bool
}

// Bound inactivity, not the total time needed for a large transfer.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c *idleConn) Read(p []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(p)
}

func (c *idleConn) Write(p []byte) (int, error) {
	c.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(p)
}

func Open(ctx context.Context, cfg config.Storage) (*Store, error) {
	if cfg.Type != "sftp" || !config.ValidStorage(cfg) {
		return nil, domain.E(domain.InvalidConfig, "无效 SSH/SFTP 配置")
	}
	verify, err := knownhosts.New(cfg.KnownHosts)
	if err != nil {
		return nil, domain.E(domain.InvalidConfig, "无法读取 known_hosts；请先独立核对服务器指纹并建立可信记录")
	}
	var signers []ssh.Signer
	if socket := os.Getenv("SSH_AUTH_SOCK"); socket != "" {
		if c, err := net.DialTimeout("unix", socket, 3*time.Second); err == nil {
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			stopAgent := context.AfterFunc(ctx, func() { c.Close() })
			if available, err := agent.NewClient(c).Signers(); err == nil {
				signers = append(signers, available...)
			}
			stopAgent()
		}
	}
	keys := []string{cfg.IdentityFile}
	if cfg.IdentityFile == "" {
		home, _ := os.UserHomeDir()
		keys = []string{filepath.Join(home, ".ssh", "id_ed25519"), filepath.Join(home, ".ssh", "id_ecdsa"), filepath.Join(home, ".ssh", "id_rsa")}
	}
	for _, key := range keys {
		b, err := os.ReadFile(key)
		if err != nil {
			continue
		}
		if signer, err := ssh.ParsePrivateKey(b); err == nil {
			signers = append(signers, signer)
		}
	}
	if len(signers) == 0 {
		return nil, domain.E(domain.AuthFailed, "无可用 SSH 密钥；加密密钥请先加入 ssh-agent")
	}
	raw, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", cfg.Address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, domain.E(domain.Internal, "SSH 连接失败；检查地址和网络")
	}
	c := &idleConn{Conn: raw, timeout: 30 * time.Second}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	failed := true
	defer func() {
		if failed {
			stop()
			c.Close()
		}
	}()
	// SSH tries each authentication method once; combine agent and file keys.
	cc, chans, reqs, err := ssh.NewClientConn(c, cfg.Address, &ssh.ClientConfig{User: cfg.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signers...)}, HostKeyCallback: verify})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, domain.E(domain.AuthFailed, "SSH 主机身份或密钥验证失败；请核对 known_hosts 和授权密钥")
	}
	client, err := files.NewClient(ssh.NewClient(cc, chans, reqs))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, domain.E(domain.UnsupportedCapability, "服务器未提供 SFTP 子系统")
	}
	s := &Store{client: client, conn: c, root: path.Clean(cfg.Root), stop: stop}
	if err := s.safe(s.root, true); err != nil {
		client.Close()
		return nil, err
	}
	failed = false
	return s, nil
}

func (s *Store) Close() error                      { s.stop(); s.client.Close(); return s.conn.Close() }
func (s *Store) Capabilities() domain.Capabilities { return domain.Capabilities{} }
func (s *Store) object(key string) string {
	return path.Join(s.root, "objects", base64.RawURLEncoding.EncodeToString([]byte(key)))
}

// A hard link publishes complete bytes atomically without replacing a server file.
// Metadata stays in the legacy layout so existing clients can still read new uploads.
func (s *Store) publishFile(key string, m domain.Manifest) error {
	if m.Kind != "file" || strings.Contains(key, "/") {
		return nil
	}
	if key == "objects" || strings.HasPrefix(key, ".") {
		return domain.E(domain.InvalidPath, "SFTP filename is reserved")
	}
	if err := s.safe(s.root, true); err != nil {
		return err
	}
	if err := s.client.Link(path.Join(s.object(key), "payload"), path.Join(s.root, key)); err != nil {
		return domain.E(domain.Conflict, "cannot publish server filename; it may exist or the server may not support hard links; legacy object kept for recovery")
	}
	return nil
}

// Reject symlinks and require the server's canonical path to stay under the configured root.
func (s *Store) safe(p string, directory bool) error {
	info, err := s.client.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return domain.E(domain.NotFound, "SFTP 对象或目录不存在")
	}
	if err != nil {
		return domain.E(domain.Internal, "无法读取 SFTP 目录")
	}
	real, err := s.client.RealPath(p)
	if err != nil || real != p || !(p == s.root || strings.HasPrefix(p, s.root+"/")) || info.Mode()&os.ModeSymlink != 0 || directory != info.IsDir() || (!directory && !info.Mode().IsRegular()) {
		return domain.E(domain.InvalidPath, "SFTP 路径必须位于配置目录内且不能是符号链接")
	}
	return nil
}

func (s *Store) Stat(ctx context.Context, key string) (domain.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return domain.ObjectInfo{}, err
	}
	if err := domain.ValidKey(key); err != nil {
		return domain.ObjectInfo{}, err
	}
	dir := s.object(key)
	for _, p := range []string{s.root, path.Join(s.root, "objects"), dir} {
		if err := s.safe(p, true); err != nil {
			return domain.ObjectInfo{}, err
		}
	}
	if err := s.safe(path.Join(dir, "manifest.json"), false); err != nil {
		return domain.ObjectInfo{}, err
	}
	f, err := s.client.Open(path.Join(dir, "manifest.json"))
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法读取 SFTP 清单")
	}
	defer f.Close()
	var m domain.Manifest
	if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&m) != nil || m.Validate() != nil || m.StorageKey != key {
		return domain.ObjectInfo{}, domain.E(domain.CorruptState, "无效 SFTP 清单")
	}
	return domain.ObjectInfo{Manifest: m}, nil
}

func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, domain.ObjectInfo, error) {
	info, err := s.Stat(ctx, key)
	if err != nil {
		return nil, info, err
	}
	p := path.Join(s.object(key), "payload")
	if err := s.safe(p, false); err != nil {
		return nil, info, err
	}
	f, err := s.client.Open(p)
	if err != nil {
		return nil, info, domain.E(domain.Internal, "无法下载 SFTP 文件")
	}
	return f, info, nil
}

func (s *Store) Put(ctx context.Context, key string, r io.Reader, m domain.Manifest, opts domain.PutOptions) (info domain.ObjectInfo, err error) {
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}()
	if err := domain.ValidKey(key); err != nil {
		return domain.ObjectInfo{}, err
	}
	if m.Validate() != nil || m.StorageKey != key {
		return domain.ObjectInfo{}, domain.E(domain.CorruptState, "无效传输清单")
	}
	if opts.Overwrite {
		return domain.ObjectInfo{}, domain.E(domain.UnsupportedCapability, "SFTP 不覆盖远端对象；请使用新 key")
	}
	if m.Kind == "file" && !strings.Contains(key, "/") {
		if key == "objects" || strings.HasPrefix(key, ".") {
			return domain.ObjectInfo{}, domain.E(domain.InvalidPath, "SFTP filename is reserved")
		}
		if _, e := s.client.Lstat(path.Join(s.root, key)); e == nil {
			return domain.ObjectInfo{}, domain.E(domain.Conflict, "server filename already exists")
		} else if !errors.Is(e, os.ErrNotExist) {
			return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot check server filename")
		}
	}
	if old, err := s.Stat(ctx, key); err == nil {
		if old.Manifest.Digest == m.Digest && old.Manifest.Kind == m.Kind {
			// A retained manifest does not prove its payload is still safe to publish.
			r, _, err := s.Get(ctx, key)
			if err != nil {
				return domain.ObjectInfo{}, err
			}
			digest, size, readErr := artifact.Digest(r)
			closeErr := r.Close()
			if readErr != nil || closeErr != nil {
				return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot verify retained SFTP payload")
			}
			if digest != m.Digest || size != m.Size || size != old.Manifest.Size {
				return domain.ObjectInfo{}, domain.E(domain.ChecksumMismatch, "retained SFTP payload does not match manifest")
			}
			return old, s.publishFile(key, m)
		}
		return domain.ObjectInfo{}, domain.E(domain.Conflict, "SFTP key 已存在；请使用新 key")
	} else if domain.Code(err) != domain.NotFound {
		return domain.ObjectInfo{}, err
	}
	if err := s.safe(s.root, true); err != nil {
		return domain.ObjectInfo{}, err
	}
	objects := path.Join(s.root, "objects")
	if err := s.client.Mkdir(objects); err == nil {
		if err := s.client.Chmod(objects, 0700); err != nil {
			return domain.ObjectInfo{}, domain.E(domain.Internal, "无法限制 SFTP 目录权限")
		}
	}
	if err := s.safe(objects, true); err != nil {
		return domain.ObjectInfo{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return domain.ObjectInfo{}, err
	}
	tmp := path.Join(objects, ".part-"+hex.EncodeToString(nonce[:]))
	if err := s.client.Mkdir(tmp); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法创建 SFTP 暂存目录")
	}
	defer func() {
		// shortcut: a lost connection can leave private .part directories; an admin cleans them after confirming no upload is active.
		s.client.Remove(path.Join(tmp, "payload"))
		s.client.Remove(path.Join(tmp, "manifest.json"))
		s.client.RemoveDirectory(tmp)
	}()
	if err := s.client.Chmod(tmp, 0700); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法限制 SFTP 目录权限")
	}
	f, err := s.client.OpenFile(path.Join(tmp, "payload"), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法创建 SFTP 文件")
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法限制 SFTP 文件权限")
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), r)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		if ctx.Err() != nil {
			return domain.ObjectInfo{}, ctx.Err()
		}
		return domain.ObjectInfo{}, domain.E(domain.Internal, "SFTP 上传失败；可用相同 key 重试")
	}
	if n != m.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != m.Digest {
		return domain.ObjectInfo{}, domain.E(domain.ChecksumMismatch, "SFTP 上传摘要不匹配")
	}
	data, _ := json.Marshal(m)
	f, err = s.client.OpenFile(path.Join(tmp, "manifest.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法创建 SFTP 清单")
	}
	_, err = f.Write(data)
	closeErr = f.Close()
	if err != nil || closeErr != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "无法写入 SFTP 清单")
	}
	if err := ctx.Err(); err != nil {
		return domain.ObjectInfo{}, err
	}
	if err := s.safe(objects, true); err != nil {
		return domain.ObjectInfo{}, err
	}
	if err := s.client.Rename(tmp, s.object(key)); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Conflict, "SFTP 发布失败或 key 已存在；可用相同 key 重试")
	}
	if err := s.publishFile(key, m); err != nil {
		return domain.ObjectInfo{}, err
	}
	return domain.ObjectInfo{Manifest: m}, nil
}

func (s *Store) List(context.Context, string, string, int) (domain.Page, error) {
	return domain.Page{}, domain.E(domain.UnsupportedCapability, "SFTP 仅支持上传和下载")
}
func (s *Store) Delete(context.Context, string, domain.DeleteOptions) error {
	return domain.E(domain.UnsupportedCapability, "SFTP 仅支持上传和下载")
}
