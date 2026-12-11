package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/qiniu-kit/xfer/apps/relay/internal/config"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/kodo"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/sftp"
)

const connectionTimeout = 15 * time.Second

func testConnection(ctx context.Context, paths config.Paths, opts options, asJSON bool, out, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, connectionTimeout)
	defer cancel()
	cfg, profile, err := config.Load(paths.Config, opts.profile)
	if err != nil {
		return fail(err, asJSON, out, stderr, "")
	}
	name := opts.storage
	if name == "" {
		name = profile.Storage
	}
	selected, ok := cfg.Storages[name]
	if !ok {
		return fail(domain.E(domain.InvalidConfig, "storage is not configured; run xfer init"), asJSON, out, stderr, "")
	}
	detail := ""
	switch selected.Type {
	case "sftp":
		store, e := sftp.Open(ctx, selected)
		err = e
		if store != nil {
			store.Close()
		}
		detail = "SSH/SFTP connected; host identity, key and directory checked. Read/write permissions are not tested."
	case "qiniu", "local":
		var ak, sk, bucket, prefix string
		if selected.Type == "qiniu" {
			bucket, prefix = selected.Bucket, selected.Prefix
			ak, err = config.ResolveCredential(selected.AccessKeyRef)
			if err == nil {
				sk, err = config.ResolveCredential(selected.SecretKeyRef)
			}
		} else {
			// The interactive Qiniu wizard retains its existing workflow.json contract.
			workflow, e := readWorkflowConfig(filepath.Join(filepath.Dir(paths.Config), "workflow.json"))
			if e != nil || opts.profile != "" || opts.storage != "" {
				return fail(domain.E(domain.InvalidConfig, "no relay configured; run xfer init, then xfer test"), asJSON, out, stderr, "")
			}
			ak, sk, bucket, prefix = workflow.AccessKey, workflow.SecretKey, workflow.Bucket, workflow.Prefix
		}
		if err == nil {
			err = kodo.New(bucket, prefix, "", ak, sk).Check(ctx)
		}
		detail = "Qiniu connected; bucket list permission checked (limit 1). Object download and upload permissions are not tested."
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = domain.E(domain.Internal, "connection check timed out after 15s; check network and server availability")
	}
	if err != nil {
		if !asJSON {
			fmt.Fprintln(stderr, "Connection check failed. Check network, credentials and permissions; run xfer init to update configuration. Timeout: 15s; Ctrl+C cancels.")
		}
		return fail(err, asJSON, out, stderr, "")
	}
	if asJSON {
		emit(out, result{SchemaVersion: 1, Status: "succeeded", Checks: []check{{Name: "connection", Status: "ok", Detail: detail}}})
	} else {
		fmt.Fprintln(out, detail)
	}
	return 0
}
