package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/qiniu-kit/xfer/apps/xfer/internal/config"
	"github.com/qiniu-kit/xfer/apps/xfer/internal/domain"
	"github.com/qiniu-kit/xfer/apps/xfer/internal/workflows"
)

type workflowConfig struct {
	Provider       string `json:"provider"`
	AccessKey      string `json:"accessKey"`
	SecretKey      string `json:"secretKey"`
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	HarborRegistry string `json:"harborRegistry,omitempty"`
	HarborProject  string `json:"harborProject,omitempty"`
}

func readWorkflowConfig(path string) (workflowConfig, error) {
	var cfg workflowConfig
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return cfg, errors.New("invalid workflow file permissions")
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil || json.Unmarshal(b, &cfg) != nil || !cfg.valid() {
		return workflowConfig{}, errors.New("invalid workflow configuration")
	}
	return cfg, nil
}

func writeWorkflowConfig(path string, cfg workflowConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".workflow-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func workflow(ctx context.Context, name string, args []string, in io.Reader, out, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, workflowUsage[name])
		return 0
	}
	paths, err := config.ResolvePaths()
	if err != nil {
		return fail(err, false, out, stderr, "")
	}
	path := filepath.Join(filepath.Dir(paths.Config), "workflow.json")
	if name == "init" {
		if len(args) != 0 {
			return fail(domain.E(domain.InvalidConfig, "用法: xfer init"), false, out, stderr, "")
		}
		if err := workflowInit(in, out, path); err != nil {
			return fail(err, false, out, stderr, "")
		}
		return 0
	}
	cfg, err := readWorkflowConfig(path)
	if err != nil {
		return fail(domain.E(domain.InvalidConfig, "全局配置缺失、无效或权限过宽；请运行 xfer init"), false, out, stderr, "")
	}
	if name == "harbor" && cfg.HarborRegistry == "" {
		return fail(domain.E(domain.InvalidConfig, "请先运行 xfer init 配置 Harbor"), false, out, stderr, "")
	}
	script, err := workflows.Script(name)
	if err != nil {
		return fail(domain.E(domain.Internal, "缺少工作流脚本"), false, out, stderr, "")
	}
	cmd := exec.CommandContext(ctx, "bash", append([]string{"-c", string(script), "xfer " + name}, args...)...)
	cmd.Env = append(os.Environ(),
		"WORKDIR="+filepath.Join(paths.Data, "workflow"),
		"QINIU_AK="+cfg.AccessKey, "QINIU_SK="+cfg.SecretKey,
		"QINIU_BUCKET="+cfg.Bucket, "QINIU_PREFIX="+cfg.Prefix,
		"QINIU_ACCOUNT=xfer-"+cfg.Bucket,
		"HARBOR_REGISTRY="+cfg.HarborRegistry, "HARBOR_PROJECT="+cfg.HarborProject)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 130
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return exit.ExitCode()
		}
		return fail(domain.E(domain.Internal, "无法运行工作流脚本，请检查 Bash 是否可用"), false, out, stderr, "")
	}
	return 0
}

var workflowUsage = map[string]string{
	"init":     "用法: xfer init\n",
	"upload":   "用法: xfer upload <文件|目录|镜像> [七牛前缀]\n      xfer upload @<镜像列表文件>\n      xfer upload init|login\n      xfer upload delete-prefix <七牛对象前缀>\n",
	"download": "用法: xfer download <镜像|@镜像列表文件> [下载目录]\n      xfer download prefix <七牛对象前缀> [下载目录]\n      xfer download login\n",
	"harbor":   "用法: xfer harbor <镜像|本地镜像包|@镜像列表文件>\n      xfer harbor pull <镜像>\n      xfer harbor login\n",
}
