package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/qiniu-kit/xfer/apps/relay/internal/config"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/sftp"
	"github.com/qiniu-kit/xfer/apps/relay/internal/tools"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

var ensureQshell = tools.EnsureQshell

func workflowInit(ctx context.Context, in io.Reader, out io.Writer, path string) error {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || runtime.GOOS == "windows" {
		return domain.E(domain.InvalidConfig, "请在 macOS 或 Linux 的交互式终端运行 xfer init")
	}
	state, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return domain.E(domain.InvalidConfig, "无法开启终端交互")
	}
	defer term.Restore(int(f.Fd()), state)
	return runWorkflowWizard(ctx, bufio.NewReader(in), out, path)
}

func runWorkflowWizard(ctx context.Context, in *bufio.Reader, out io.Writer, path string) error {
	canceled := domain.E(domain.Interrupted, "初始化已取消")
	selected, escape := 0, 0
	fmt.Fprint(out, "选择存储厂商（↑/↓ 切换，Enter 确认，Ctrl+C 取消）\r\n")
	show := func() {
		fmt.Fprint(out, "\r\x1b[2K")
		for i, label := range []string{"七牛 Kodo", "自有服务器 SSH/SFTP", "取消"} {
			if selected == i {
				fmt.Fprint(out, "> ")
			} else {
				fmt.Fprint(out, "  ")
			}
			fmt.Fprint(out, label+"  ")
		}
	}
	show()
menu:
	for {
		key, err := in.ReadByte()
		if err != nil || key == 3 || key == 4 {
			fmt.Fprint(out, "\r\n")
			return canceled
		}
		switch {
		case key == '\r' || key == '\n':
			fmt.Fprint(out, "\r\n")
			if selected == 2 {
				return canceled
			}
			break menu
		case key == '\x1b':
			escape = 1
		case escape == 1 && (key == '[' || key == 'O'):
			escape = 2
		case escape == 2 && (key == 'A' || key == 'B'):
			if key == 'A' {
				selected = (selected + 2) % 3
			} else {
				selected = (selected + 1) % 3
			}
			escape = 0
			show()
		default:
			escape = 0
		}
	}

	t := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{in, out}, "")
	if selected == 1 {
		return initSSH(ctx, in, out, t, filepath.Join(filepath.Dir(path), "config.yaml"))
	}
	cfg := workflowConfig{Provider: "qiniu"}
	var err error
	for _, field := range []struct {
		prompt string
		dst    *string
		hidden bool
	}{
		{"七牛 Access Key (AK): ", &cfg.AccessKey, true},
		{"七牛 Secret Key (SK): ", &cfg.SecretKey, true},
		{"存储空间 (Bucket): ", &cfg.Bucket, false},
		{"对象前缀 [xfer]: ", &cfg.Prefix, false},
		{"Harbor 地址（可选，如 harbor.example.com:443，回车跳过）: ", &cfg.HarborRegistry, false},
		{"Harbor 项目: ", &cfg.HarborProject, false},
	} {
		if field.dst == &cfg.HarborProject && cfg.HarborRegistry == "" {
			break
		}
		if field.hidden {
			*field.dst, err = t.ReadPassword(field.prompt)
		} else {
			t.SetPrompt(field.prompt)
			*field.dst, err = t.ReadLine()
		}
		if err != nil {
			fmt.Fprint(out, "\r\n")
			return canceled
		}
		*field.dst = strings.TrimSpace(*field.dst)
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "xfer"
	}
	if !cfg.valid() {
		return domain.E(domain.InvalidConfig, "请检查 AK、SK、Bucket、对象前缀及 Harbor 地址和项目")
	}
	old, err := readWorkflowConfig(path)
	if err == nil && old != cfg {
		t.SetPrompt("已有七牛配置；输入 replace 确认替换（保留 .backup），回车取消: ")
		answer, err := t.ReadLine()
		if err != nil || answer != "replace" {
			return canceled
		}
	}
	paths, err := config.ResolvePaths()
	if err != nil {
		return err
	}
	fmt.Fprint(out, "准备官方 qshell v"+tools.QshellVersion+"（SHA256 校验，最长 10 分钟，Ctrl+C 取消）\r\n")
	if err := prepareCancelable(ctx, in, func(ctx context.Context) error {
		p, err := ensureQshell(ctx, paths.Data)
		if err == nil {
			fmt.Fprintf(out, "qshell 已就绪：%s\r\n", p)
		}
		return err
	}); err != nil {
		return err
	}
	if old != cfg {
		if err := backupConfig(path); err != nil {
			return err
		}
	}
	if err := writeWorkflowConfig(path, cfg); err != nil {
		return domain.E(domain.InvalidConfig, "无法保存全局配置")
	}
	fmt.Fprintf(out, "已保存七牛配置：%s\r\n", path)
	return nil
}

func prepareCancelable(ctx context.Context, in *bufio.Reader, action func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			b, err := in.ReadByte()
			if err != nil {
				return
			}
			if b == 3 || b == 4 {
				cancel()
				return
			}
		}
	}()
	return action(ctx)
}

func backupConfig(path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	if err := os.Link(path, path+".backup"); err != nil && !os.IsExist(err) {
		return domain.E(domain.InvalidConfig, "无法保留旧配置备份")
	}
	return nil
}

func initSSH(ctx context.Context, in *bufio.Reader, out io.Writer, t *term.Terminal, file string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return domain.E(domain.InvalidConfig, "无法读取用户目录")
	}
	s := config.Storage{Type: "sftp"}
	name := ""
	for _, field := range []struct {
		prompt   string
		dst      *string
		fallback string
	}{
		{"新配置名称 [ssh]: ", &name, "ssh"},
		{"服务器地址（含端口，如 relay.example.com:22）: ", &s.Address, ""},
		{"SSH 用户: ", &s.User, ""},
		{"已存在的远端专用绝对目录（不接受符号链接）: ", &s.Root, ""},
		{"私钥绝对路径（回车使用 ssh-agent 或 ~/.ssh 默认密钥）: ", &s.IdentityFile, ""},
		{"known_hosts 绝对路径 [~/.ssh/known_hosts]: ", &s.KnownHosts, filepath.Join(home, ".ssh", "known_hosts")},
	} {
		t.SetPrompt(field.prompt)
		value, err := t.ReadLine()
		if err != nil {
			return domain.E(domain.Interrupted, "初始化已取消")
		}
		*field.dst = strings.TrimSpace(value)
		if *field.dst == "" {
			*field.dst = field.fallback
		}
	}
	if domain.ValidKey(name) != nil || strings.ContainsAny(name, "/ \t\r\n") || !config.ValidStorage(s) {
		return domain.E(domain.InvalidConfig, "请检查名称、服务器、目录、私钥和 known_hosts")
	}
	cfg, _, err := config.Load(file, "")
	if err != nil {
		return err
	}
	if old, ok := cfg.Storages[name]; ok && old != s {
		return domain.E(domain.Conflict, "配置名称已存在；请重试并使用新名称")
	}
	if old, ok := cfg.Profiles[name]; ok && old.Storage != name {
		return domain.E(domain.Conflict, "Profile 名称已存在；请使用新名称")
	}
	fmt.Fprint(out, "验证 SSH 主机身份和 SFTP 目录（Ctrl+C 取消）\r\n")
	if err := prepareCancelable(ctx, in, func(ctx context.Context) error {
		store, err := sftp.Open(ctx, s)
		if err == nil {
			store.Close()
		}
		return err
	}); err != nil {
		return err
	}
	cfg.Storages[name] = s
	cfg.Profiles[name] = config.Profile{Storage: name, MaxWorkingBytes: 10 << 30}
	cfg.CurrentProfile = name
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return domain.E(domain.Internal, "无法编码配置")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return domain.E(domain.InvalidConfig, "无法创建配置目录")
	}
	if err := backupConfig(file); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".config-*")
	if err != nil {
		return domain.E(domain.InvalidConfig, "无法保存配置")
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return domain.E(domain.InvalidConfig, "无法保存配置")
	}
	fmt.Fprintf(out, "已添加 SSH/SFTP profile %s，原配置已保留；使用 xfer upload 文件名 / xfer download 文件名，旧 put/get 参数仍可使用。\r\n", name)
	return nil
}

func (cfg workflowConfig) valid() bool {
	key := func(s string) bool {
		return s != "" && strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) == -1
	}
	if cfg.Provider != "qiniu" || !key(cfg.AccessKey) || !key(cfg.SecretKey) ||
		cfg.Bucket == "" || strings.Trim(cfg.Bucket, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" ||
		domain.ValidKey(cfg.Prefix) != nil || strings.IndexFunc(cfg.Prefix, unicode.IsControl) >= 0 {
		return false
	}
	return (cfg.HarborRegistry == "" && cfg.HarborProject == "") ||
		(key(cfg.HarborRegistry) && !strings.ContainsAny(cfg.HarborRegistry, "/\\@?#") &&
			key(cfg.HarborProject) && !strings.ContainsRune(cfg.HarborProject, '/') && domain.ValidKey(cfg.HarborProject) == nil)
}
