package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/qiniu-kit/xfer/apps/relay/internal/app"
	"github.com/qiniu-kit/xfer/apps/relay/internal/config"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/state"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/kodo"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/local"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/sftp"
)

var Version = "dev"
var Commit = "unknown"
var BuildTime = "unknown"

type result struct {
	SchemaVersion int            `json:"schemaVersion"`
	TaskID        string         `json:"taskId,omitempty"`
	Status        string         `json:"status"`
	Bytes         int64          `json:"bytes"`
	Digest        string         `json:"digest"`
	ErrorCode     string         `json:"errorCode"`
	Kind          string         `json:"kind,omitempty"`
	Version       string         `json:"version,omitempty"`
	Commit        string         `json:"commit,omitempty"`
	BuildTime     string         `json:"buildTime,omitempty"`
	OS            string         `json:"os,omitempty"`
	Arch          string         `json:"arch,omitempty"`
	Checks        []check        `json:"checks,omitempty"`
	Config        *config.Config `json:"config,omitempty"`
	Tasks         []state.Task   `json:"tasks,omitempty"`
	Task          *state.Task    `json:"task,omitempty"`
}
type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}
	if len(args) != 0 {
		if _, ok := workflowUsage[args[0]]; ok {
			if len(args) == 2 && (args[1] == "--help" || args[1] == "-h" || args[1] == "help") {
				fmt.Fprint(stdout, workflowUsage[args[0]])
				return 0
			}
			// SSH uses the native transfer pipeline; Kodo retains its existing workflow.
			native := false
			if args[0] == "upload" || args[0] == "download" {
				paths, err := config.ResolvePaths()
				if err != nil {
					return fail(err, jsonOutput, stdout, stderr, "")
				}
				cfg, profile, err := config.Load(paths.Config, "")
				if err != nil {
					return fail(err, jsonOutput, stdout, stderr, "")
				}
				native = cfg.Storages[profile.Storage].Type == "sftp"
			}
			if !native {
				return workflow(ctx, args[0], args[1:], os.Stdin, stdout, stderr)
			}
		}
	}
	opts, positionals, err := parse(args)
	if err != nil {
		return fail(err, jsonOutput, stdout, stderr, "")
	}
	if opts.json {
		jsonOutput = true
	}
	if len(positionals) == 0 {
		positionals = []string{"help"}
	}
	cmd := positionals[0]
	args = positionals[1:]
	base := result{SchemaVersion: 1, Status: "succeeded", Digest: "", ErrorCode: ""}
	if cmd == "help" {
		if len(args) > 0 {
			return fail(domain.E(domain.InvalidConfig, "unexpected argument"), jsonOutput, stdout, stderr, "")
		}
		if jsonOutput {
			emit(stdout, base)
		} else {
			fmt.Fprint(stdout, usage)
		}
		return 0
	}
	if cmd == "version" {
		if len(args) > 0 {
			return fail(domain.E(domain.InvalidConfig, "unexpected argument"), jsonOutput, stdout, stderr, "")
		}
		base.Version = Version
		base.Commit = Commit
		base.BuildTime = BuildTime
		base.OS, base.Arch = runtime.GOOS, runtime.GOARCH
		if jsonOutput {
			emit(stdout, base)
		} else {
			fmt.Fprintf(stdout, "xfer %s (%s, %s)\n", Version, Commit, BuildTime)
		}
		return 0
	}
	paths, err := config.ResolvePaths()
	if err != nil {
		return fail(err, jsonOutput, stdout, stderr, "")
	}
	if cmd == "test" {
		if len(args) != 0 {
			return fail(domain.E(domain.InvalidConfig, "usage: xfer test [--profile <name>] [--json]"), jsonOutput, stdout, stderr, "")
		}
		return testConnection(ctx, paths, opts, jsonOutput, stdout, stderr)
	}
	cfg, profile, err := config.Load(paths.Config, opts.profile)
	if err != nil {
		return fail(err, jsonOutput, stdout, stderr, "")
	}
	storage := opts.storage
	if storage == "" {
		storage = profile.Storage
	}
	selected, ok := cfg.Storages[storage]
	if !ok {
		return fail(domain.E(domain.InvalidConfig, "storage is not configured"), jsonOutput, stdout, stderr, "")
	}
	if cmd == "doctor" {
		if len(args) > 0 {
			return fail(domain.E(domain.InvalidConfig, "unexpected argument"), jsonOutput, stdout, stderr, "")
		}
		base.Checks = []check{{Name: "cli", Status: "ok"}, {Name: "config", Status: "ok"}, {Name: "working-byte-limit", Status: "ok", Detail: fmt.Sprint(profile.MaxWorkingBytes)}}
		for _, p := range []struct{ name, path string }{{"data", paths.Data}, {"tasks", paths.Tasks}, {"tmp", paths.Tmp}, {"objects", paths.Objects}} {
			if err := os.MkdirAll(p.path, 0700); err != nil {
				base.Checks = append(base.Checks, check{p.name, "failed", "directory unavailable"})
				base.Status = "failed"
				continue
			}
			f, e := os.CreateTemp(p.path, ".doctor-*")
			if e != nil {
				base.Checks = append(base.Checks, check{p.name, "failed", "directory not writable"})
				base.Status = "failed"
			} else {
				f.Close()
				os.Remove(f.Name())
				base.Checks = append(base.Checks, check{p.name, "ok", ""})
			}
		}
		if base.Status == "failed" {
			base.ErrorCode = domain.DiskLimit
		}
		if jsonOutput {
			emit(stdout, base)
		} else {
			for _, c := range base.Checks {
				fmt.Fprintf(stdout, "%s: %s\n", c.Name, c.Status)
			}
		}
		if base.Status == "failed" {
			return 1
		}
		return 0
	}
	if cmd == "config" && len(args) == 1 && args[0] == "show" {
		redacted := config.Redacted(cfg)
		base.Config = &redacted
		if jsonOutput {
			emit(stdout, base)
		} else {
			b, _ := json.MarshalIndent(redacted, "", "  ")
			fmt.Fprintln(stdout, string(b))
		}
		return 0
	}
	tasks := state.Store{Dir: paths.Tasks}
	if selected.Type == "qiniu" || selected.Type == "sftp" {
		scope := sha256.Sum256([]byte(selected.Bucket + "\x00" + selected.Prefix + "\x00" + selected.Address + "\x00" + selected.User + "\x00" + selected.Root))
		tasks.Dir = filepath.Join(paths.Tasks, fmt.Sprintf("%s-%x", selected.Type, scope))
	}
	resumeID := ""
	if cmd == "task" {
		if len(args) == 1 && args[0] == "list" {
			list, e := tasks.List()
			if e != nil {
				return fail(e, jsonOutput, stdout, stderr, "")
			}
			base.Tasks = list
			if jsonOutput {
				emit(stdout, base)
			} else {
				for _, t := range list {
					fmt.Fprintf(stdout, "%s %s %s\n", t.ID, t.Operation, t.Status)
				}
			}
			return 0
		}
		if len(args) == 2 && args[0] == "show" {
			t, e := tasks.Load(args[1])
			if e != nil {
				return fail(e, jsonOutput, stdout, stderr, "")
			}
			base.Task = &t
			if jsonOutput {
				emit(stdout, base)
			} else {
				b, _ := json.MarshalIndent(t, "", "  ")
				fmt.Fprintln(stdout, string(b))
			}
			return 0
		}
		if len(args) == 2 && args[0] == "resume" {
			if selected.Type != "local" {
				return fail(domain.E(domain.UnsupportedCapability, "remote task resume is not supported; retry the original command"), jsonOutput, stdout, stderr, "")
			}
			t, e := tasks.Load(args[1])
			if e != nil {
				return fail(e, jsonOutput, stdout, stderr, "")
			}
			if opts.source == "" {
				return fail(domain.E(domain.InvalidConfig, "--source is required for local retry"), jsonOutput, stdout, stderr, t.ID)
			}
			resumeID = t.ID
			cmd = t.Operation
			args = []string{opts.source}
			if cmd != "put" && cmd != "get" {
				return fail(domain.E(domain.CorruptState, "invalid task operation"), jsonOutput, stdout, stderr, t.ID)
			}
		}
	}
	a := app.App{Provider: local.Store{Root: paths.Objects}, Tasks: tasks, Tmp: paths.Tmp, MaxWorkingBytes: profile.MaxWorkingBytes}
	if selected.Type == "sftp" && (cmd == "put" || cmd == "get" || cmd == "upload" || cmd == "download") {
		store, err := sftp.Open(ctx, selected)
		if err != nil {
			return fail(err, jsonOutput, stdout, stderr, "")
		}
		defer store.Close()
		a.Provider = store
	}
	if selected.Type == "qiniu" && (cmd == "put" || cmd == "get") {
		if cmd == "put" && opts.overwrite {
			return fail(domain.E(domain.UnsupportedCapability, "Kodo does not support overwriting remote references"), jsonOutput, stdout, stderr, "")
		}
		ak, err := config.ResolveCredential(selected.AccessKeyRef)
		if err != nil {
			return fail(err, jsonOutput, stdout, stderr, "")
		}
		sk, err := config.ResolveCredential(selected.SecretKeyRef)
		if err != nil {
			return fail(err, jsonOutput, stdout, stderr, "")
		}
		a.Provider = kodo.New(selected.Bucket, selected.Prefix, selected.DownloadOrigin, ak, sk)
		a.MaxWorkingBytes = min(a.MaxWorkingBytes, kodo.MaxSize)
	}
	var t state.Task
	if cmd == "upload" || cmd == "download" {
		if len(args) != 1 || opts.key != "" || opts.output != "" || opts.overwrite {
			return fail(domain.E(domain.InvalidConfig, "usage: xfer upload <file> | xfer download <filename>"), jsonOutput, stdout, stderr, "")
		}
		if cmd == "upload" {
			info, e := os.Lstat(args[0])
			if e != nil || !info.Mode().IsRegular() {
				return fail(domain.E(domain.InvalidPath, "upload requires a regular file"), jsonOutput, stdout, stderr, "")
			}
			opts.key = filepath.Base(args[0])
			if _, e := a.Provider.Stat(ctx, opts.key); e == nil {
				return fail(domain.E(domain.Conflict, "filename already exists on server"), jsonOutput, stdout, stderr, "")
			} else if domain.Code(e) != domain.NotFound {
				return fail(e, jsonOutput, stdout, stderr, "")
			}
			cmd = "put"
		} else {
			if filepath.Base(args[0]) != args[0] || domain.ValidKey(args[0]) != nil {
				return fail(domain.E(domain.InvalidPath, "download requires a filename without a remote path"), jsonOutput, stdout, stderr, "")
			}
			opts.output = args[0]
			if _, e := os.Lstat(opts.output); e == nil {
				return fail(domain.E(domain.Conflict, "local filename already exists"), jsonOutput, stdout, stderr, "")
			} else if !errors.Is(e, os.ErrNotExist) {
				return fail(domain.E(domain.InvalidPath, "cannot check local filename"), jsonOutput, stdout, stderr, "")
			}
			cmd = "get"
		}
	}
	switch cmd {
	case "put":
		if len(args) != 1 || opts.key == "" || opts.output != "" {
			return fail(domain.E(domain.InvalidConfig, "usage: xfer put <path> --key <key>"), jsonOutput, stdout, stderr, "")
		}
		if resumeID != "" {
			t, err = a.ResumePut(ctx, resumeID, args[0], opts.key, opts.overwrite)
		} else {
			t, err = a.Put(ctx, args[0], opts.key, opts.overwrite)
		}
	case "get":
		if len(args) != 1 || opts.output == "" || opts.key != "" {
			return fail(domain.E(domain.InvalidConfig, "usage: xfer get <key> -o <path>"), jsonOutput, stdout, stderr, "")
		}
		if resumeID != "" {
			t, err = a.ResumeGet(ctx, resumeID, args[0], opts.output, opts.overwrite)
		} else {
			t, err = a.Get(ctx, args[0], opts.output, opts.overwrite)
		}
	default:
		return fail(domain.E(domain.InvalidConfig, "unknown command"), jsonOutput, stdout, stderr, "")
	}
	if err != nil {
		return fail(err, jsonOutput, stdout, stderr, t.ID)
	}
	base.TaskID = t.ID
	base.Bytes = t.Bytes
	base.Digest = t.Digest
	if cmd == "put" {
		info, e := a.Provider.Stat(ctx, opts.key)
		if e == nil {
			base.Kind = info.Manifest.Kind
		}
	} else {
		info, e := a.Provider.Stat(ctx, args[0])
		if e == nil {
			base.Kind = info.Manifest.Kind
		}
	}
	if jsonOutput {
		emit(stdout, base)
	} else {
		fmt.Fprintf(stdout, "%s %s %d %s\n", cmd, t.ID, t.Bytes, t.Digest)
	}
	return 0
}

type options struct {
	json, nonInteractive, overwrite       bool
	profile, storage, key, output, source string
}

func parse(args []string) (options, []string, error) {
	var o options
	pos := []string{}
	for i := 0; i < len(args); i++ {
		v := args[i]
		switch v {
		case "--json":
			o.json = true
		case "--non-interactive":
			o.nonInteractive = true
		case "--overwrite":
			o.overwrite = true
		case "--profile", "--storage", "--key", "-o", "--output", "--source":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "-") {
				return o, nil, domain.E(domain.InvalidConfig, "missing option value")
			}
			switch v {
			case "--profile":
				o.profile = args[i]
			case "--storage":
				o.storage = args[i]
			case "--key":
				o.key = args[i]
			case "--source":
				o.source = args[i]
			default:
				o.output = args[i]
			}
		default:
			if strings.HasPrefix(v, "-") {
				return o, nil, domain.E(domain.InvalidConfig, "unknown option")
			}
			pos = append(pos, v)
		}
	}
	return o, pos, nil
}
func emit(w io.Writer, v result) { _ = json.NewEncoder(w).Encode(v) }
func fail(err error, asJSON bool, out, stderr io.Writer, taskID string) int {
	code := domain.Code(err)
	r := result{SchemaVersion: 1, TaskID: taskID, Status: "failed", Digest: "", ErrorCode: code}
	if asJSON {
		emit(out, r)
	} else {
		var safe *domain.Error
		if errors.As(err, &safe) {
			fmt.Fprintln(stderr, safe)
		} else {
			fmt.Fprintln(stderr, code)
		}
	}
	if code == domain.Interrupted {
		return 130
	}
	if code == domain.InvalidConfig || code == domain.InvalidPath {
		return 2
	}
	return 1
}

const usage = `xfer: local resource transfer

Commands:
  xfer init
  xfer upload <path|image|@list> [prefix]
  xfer download <image|@list> [directory]
  xfer harbor <image|archive|@list>
  xfer help
  xfer version [--json]
  xfer test [--profile <name>] [--json]
  xfer doctor [--non-interactive] [--json]
  xfer config show [--json]
  xfer put <path> --key <key> [--overwrite] [--json]
  xfer get <key> -o <path> [--overwrite] [--json]
  xfer task list [--json]
  xfer task show <id> [--json]
  xfer task resume <id> --source <path> --key <key> [--overwrite]
  xfer task resume <id> --source <key> -o <path> [--overwrite]

Options: --profile <name>, --storage <name>, --non-interactive
`
