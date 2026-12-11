package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

// Stage only validated keys, then publish beneath an opened destination without overwriting.
func downloadWorkflowFiles(ctx context.Context, qshell string, cfg workflowConfig, dest string, out, stderr io.Writer) error {
	stage, err := os.MkdirTemp("", "xfer-receive-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, qshell, args...)
		cmd.Stdout, cmd.Stderr = stderr, stderr
		if err := cmd.Run(); err != nil {
			return domain.E(domain.Internal, "Kodo command failed; destination files preserved")
		}
		return nil
	}
	if err := run("account", "-w", cfg.AccessKey, cfg.SecretKey, "xfer-"+cfg.Bucket); err != nil {
		return err
	}
	prefix := cfg.Prefix + "/files/"
	list := filepath.Join(stage, "keys.txt")
	if err := run("listbucket2", cfg.Bucket, "--show-fields", "Key", "--prefix", prefix, "-o", list); err != nil {
		return err
	}
	b, err := os.ReadFile(list)
	if err != nil {
		return err
	}
	var keys []string
	for _, key := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		key = strings.TrimSuffix(key, "\r")
		if key == "" || key == "Key" {
			continue
		}
		rel := strings.TrimPrefix(key, prefix)
		if !strings.HasPrefix(key, prefix) || rel == "" || path.Clean(rel) != rel || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\\\t\r") {
			return domain.E(domain.InvalidPath, "Kodo returned an unsafe or out-of-prefix object key")
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return domain.E(domain.NotFound, "no files under the configured Kodo files prefix")
	}
	if err := os.WriteFile(list, []byte(strings.Join(keys, "\n")+"\n"), 0600); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, key := range keys {
		rel := strings.TrimPrefix(key, prefix)
		if _, err := root.Lstat(rel); !os.IsNotExist(err) {
			return domain.E(domain.Conflict, "destination already exists or cannot be safely accessed: "+rel)
		}
		parent := ""
		for _, part := range strings.Split(path.Dir(rel), "/") {
			parent = path.Join(parent, part)
			info, err := root.Lstat(parent)
			if os.IsNotExist(err) {
				err = root.Mkdir(parent, 0700)
			} else if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
				return domain.E(domain.InvalidPath, "destination parent must be a real directory")
			}
			if err != nil {
				return err
			}
		}
	}
	payload := filepath.Join(stage, "payload")
	failures := filepath.Join(stage, "failures.txt")
	if err := run("qdownload2", "--bucket="+cfg.Bucket, "--prefix="+prefix, "--key-file="+list, "--dest-dir="+payload, "--check-hash", "--check-size", "--failure-list="+failures); err != nil {
		return err
	}
	if b, err := os.ReadFile(failures); err != nil && !os.IsNotExist(err) || len(b) != 0 {
		return domain.E(domain.Internal, "Kodo download incomplete; destination files preserved")
	}
	// Validate the entire batch before creating any destination file.
	for _, key := range keys {
		info, err := os.Lstat(filepath.Join(payload, filepath.FromSlash(key)))
		if err != nil || !info.Mode().IsRegular() {
			return domain.E(domain.InvalidPath, "Kodo download missing or not a regular file")
		}
	}
	for _, key := range keys {
		rel := strings.TrimPrefix(key, prefix)
		src, err := os.Open(filepath.Join(payload, filepath.FromSlash(key)))
		if err != nil {
			return err
		}
		dst, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			src.Close()
			return domain.E(domain.Conflict, "destination exists or cannot be created: "+rel)
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil {
			root.Remove(rel)
			return domain.E(domain.Internal, "cannot save received file")
		}
		fmt.Fprintln(out, filepath.Join(dest, filepath.FromSlash(rel)))
	}
	return nil
}
