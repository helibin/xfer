package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

const QshellVersion = "2.22.1"

// SHA256 from https://api.github.com/repos/qiniu/qshell/releases/tags/v2.22.1.
var qshellHashes = map[string]string{
	"darwin-amd64": "b92436f86e394e990abee3a671210602af8586ef3beb457171690a1e1f9e1efa",
	"darwin-arm64": "94b3aa826bfe670d622741b65862bf14aa4ad1bab6ddaf497c6a9892ed40432b",
	"linux-amd64":  "00948f3af4529dc69b2c93d3bc35e7ebf6374f2648ef7749be32440f33dcf9d3",
	"linux-arm64":  "4e3027d0974b86bf0ad44b5996c5f303661b274b22ad0f6b50c24292ac3ced40",
}

func EnsureQshell(ctx context.Context, root string) (string, error) {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	hash, ok := qshellHashes[platform]
	if !ok {
		return "", domain.E(domain.UnsupportedCapability, "qshell 自动准备仅支持 macOS/Linux amd64/arm64")
	}
	url := "https://github.com/qiniu/qshell/releases/download/v" + QshellVersion + "/qshell-v" + QshellVersion + "-" + platform + ".tar.gz"
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return ensureQshell(ctx, root, platform, url, hash, http.DefaultClient)
}

func ensureQshell(ctx context.Context, root, platform, url, expected string, client *http.Client) (string, error) {
	dir := filepath.Join(root, "tools", "qshell-"+QshellVersion+"-"+platform)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", domain.E(domain.InvalidConfig, "无法创建用户工具目录")
	}
	archive := filepath.Join(dir, "qshell.tar.gz")
	data, _ := os.ReadFile(archive)
	if fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", domain.E(domain.Internal, "无法准备 qshell 请求")
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", domain.E(domain.Internal, "qshell 官方下载失败；检查网络后重新运行 xfer init")
		}
		defer resp.Body.Close()
		data, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if err != nil || resp.StatusCode != http.StatusOK {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", domain.E(domain.Internal, "qshell 官方下载不完整；重新运行 xfer init 重试")
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != expected {
			return "", domain.E(domain.ChecksumMismatch, "qshell SHA256 校验失败；未安装，请重新运行 xfer init")
		}
		if err := atomicFile(archive, data, 0600); err != nil {
			return "", domain.E(domain.Internal, "无法保存 qshell 归档")
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", domain.E(domain.CorruptState, "无效 qshell 归档")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return "", domain.E(domain.CorruptState, "qshell 归档缺少可执行文件")
		}
		if filepath.Base(h.Name) != "qshell" || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size <= 0 || h.Size > 128<<20 {
			return "", domain.E(domain.CorruptState, "无效 qshell 文件大小")
		}
		binary, err := io.ReadAll(tr)
		if err != nil {
			return "", domain.E(domain.CorruptState, "qshell 解包失败")
		}
		path := filepath.Join(dir, "qshell")
		old, readErr := os.ReadFile(path)
		info, statErr := os.Lstat(path)
		if readErr == nil && statErr == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0700 && bytes.Equal(old, binary) {
			return path, nil
		}
		if err := atomicFile(path, binary, 0700); err != nil {
			return "", domain.E(domain.Internal, "无法安装用户 qshell")
		}
		return path, nil
	}
}

func atomicFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".qshell-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
