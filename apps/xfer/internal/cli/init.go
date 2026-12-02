package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"unicode"

	"github.com/qiniu-kit/xfer/apps/xfer/internal/domain"
	"golang.org/x/term"
)

func workflowInit(in io.Reader, out io.Writer, path string) error {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || runtime.GOOS == "windows" {
		return domain.E(domain.InvalidConfig, "请在 macOS 或 Linux 的交互式终端运行 xfer init")
	}
	state, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return domain.E(domain.InvalidConfig, "无法开启终端交互")
	}
	defer term.Restore(int(f.Fd()), state)
	return runWorkflowWizard(bufio.NewReader(in), out, path)
}

func runWorkflowWizard(in *bufio.Reader, out io.Writer, path string) error {
	canceled := domain.E(domain.Interrupted, "初始化已取消")
	selected, escape := 0, 0
	fmt.Fprint(out, "选择存储厂商（↑/↓ 切换，Enter 确认，Ctrl+C 取消）\r\n")
	show := func() {
		if selected == 0 {
			fmt.Fprint(out, "\r\x1b[2K> 七牛 Kodo    取消")
		} else {
			fmt.Fprint(out, "\r\x1b[2K  七牛 Kodo  > 取消")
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
			if selected != 0 {
				return canceled
			}
			break menu
		case key == '\x1b':
			escape = 1
		case escape == 1 && (key == '[' || key == 'O'):
			escape = 2
		case escape == 2 && (key == 'A' || key == 'B'):
			selected = 1 - selected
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
	if err := writeWorkflowConfig(path, cfg); err != nil {
		return domain.E(domain.InvalidConfig, "无法保存全局配置")
	}
	fmt.Fprintf(out, "已保存七牛配置：%s\r\n", path)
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
