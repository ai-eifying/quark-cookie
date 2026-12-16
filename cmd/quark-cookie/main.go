package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
)

const usageText = `用法：quark-cookie [选项]

夸克网盘扫码登录并获取 Cookie

选项：
  --timeout SECONDS   等待扫码确认的超时秒数（默认：300）
  -o, --output FILE   Cookie 保存路径（默认：quark_cookie.txt；用 - 表示不保存）
  --qr-image FILE     二维码 PNG 保存路径（默认：quark_qr.png；用 - 表示不保存）
  --no-ascii          不在终端显示 ASCII 二维码
  --json              以 JSON 格式输出到 stdout
  -h, --help          显示帮助信息并退出

示例：
  quark-cookie
  quark-cookie -o /tmp/quark.txt --no-ascii
  quark-cookie --qr-image /tmp/quark_qr.png --json
`

type options struct {
	timeout    int
	output     string
	qrImage    string
	noASCII    bool
	jsonOutput bool
}

type jsonOutput struct {
	Cookie     string            `json:"cookie"`
	Cookies    map[string]string `json:"cookies"`
	ObtainedAt int64             `json:"obtained_at"`
	Nickname   string            `json:"nickname,omitempty"`
}

var errHelp = errors.New("help requested")

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	opts, err := parseArgs(args)
	if errors.Is(err, errHelp) {
		fmt.Print(usageText)
		return 0
	}
	if err != nil {
		fmt.Fprint(os.Stderr, usageText)
		eprint("错误：" + err.Error())
		return 2
	}
	if opts.timeout < 1 {
		eprint("错误：--timeout 必须大于 0")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := workflow(ctx, opts); err != nil {
		if ctx.Err() != nil {
			eprint("\n已取消。")
			return 130
		}
		eprint("错误：" + err.Error())
		return 1
	}
	return 0
}

func parseArgs(args []string) (options, error) {
	opts := options{
		timeout: 300,
		output:  "quark_cookie.txt",
		qrImage: "quark_qr.png",
	}

	setTimeout := func(value string) error {
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return fmt.Errorf("参数 --timeout 的值无效：%s", value)
		}
		opts.timeout = parsed
		return nil
	}
	takeValue := func(index *int, name string) (string, error) {
		if *index+1 >= len(args) {
			return "", fmt.Errorf("参数 %s 需要一个值", name)
		}
		*index = *index + 1
		return args[*index], nil
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			return opts, errHelp
		case arg == "--no-ascii":
			opts.noASCII = true
		case arg == "--json":
			opts.jsonOutput = true
		case arg == "--timeout":
			value, err := takeValue(&i, "--timeout")
			if err != nil {
				return opts, err
			}
			if err := setTimeout(value); err != nil {
				return opts, err
			}
		case strings.HasPrefix(arg, "--timeout="):
			if err := setTimeout(strings.TrimPrefix(arg, "--timeout=")); err != nil {
				return opts, err
			}
		case arg == "-o" || arg == "--output":
			value, err := takeValue(&i, arg)
			if err != nil {
				return opts, err
			}
			opts.output = value
		case strings.HasPrefix(arg, "--output="):
			opts.output = strings.TrimPrefix(arg, "--output=")
		case strings.HasPrefix(arg, "-o") && len(arg) > 2:
			opts.output = arg[2:]
		case arg == "--qr-image":
			value, err := takeValue(&i, "--qr-image")
			if err != nil {
				return opts, err
			}
			opts.qrImage = value
		case strings.HasPrefix(arg, "--qr-image="):
			opts.qrImage = strings.TrimPrefix(arg, "--qr-image=")
		case arg == "--":
			if i+1 < len(args) {
				return opts, fmt.Errorf("多余的参数：%s", strings.Join(args[i+1:], " "))
			}
			i = len(args)
		default:
			return opts, fmt.Errorf("无法识别的参数：%s", arg)
		}
	}
	return opts, nil
}

func workflow(ctx context.Context, opts options) error {
	s := newSession()

	token, qrURL, err := fetchQR(ctx, s)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	qr, err := makeQR(qrURL)
	if err != nil {
		return loginErrorf("生成二维码失败：%v", err)
	}
	matrix := qrMatrix(qr, qrBorder)

	if !opts.noASCII {
		eprint("请使用夸克 App 扫描下面的二维码，并在手机上确认登录：")
		eprint("")
		if _, err := fmt.Fprint(os.Stderr, renderASCII(matrix)); err != nil {
			eprint(fmt.Sprintf("警告：终端无法显示二维码（%v）", err))
			eprint("二维码内容：" + qrURL)
		}
		eprint("")
	} else {
		eprint("请使用夸克 App 扫描二维码，并在手机上确认登录。")
	}

	if opts.qrImage != "-" {
		imagePath := expandHome(opts.qrImage)
		if saveQRImage(matrix, qrURL, imagePath) {
			eprint("二维码已保存：" + absPath(imagePath))
		}
	}
	if opts.noASCII && opts.qrImage == "-" {
		eprint("二维码内容：" + qrURL)
	}

	eprint(fmt.Sprintf("等待扫码确认（最长 %d 秒，按 Ctrl+C 取消）……", opts.timeout))
	ticket, err := waitForTicket(ctx, s, token, opts.timeout)
	if err != nil {
		return err
	}

	eprint("登录成功，正在换取 Cookie……")
	cookies, userInfo, err := exchangeCookie(ctx, s, ticket)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	cookieString := formatCookieString(cookies)
	ok, detail, err := verifyCookie(ctx, cookieString)
	if err != nil {
		return err
	}
	if ok {
		eprint("Cookie 验证成功。")
	} else {
		eprint(fmt.Sprintf("警告：Cookie 验证未通过（%s），仍会输出结果，请在目标程序中确认。", detail))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if opts.output != "-" {
		outPath := expandHome(opts.output)
		if err := saveCookieFile(outPath, cookieString); err != nil {
			return err
		}
		eprint(fmt.Sprintf("Cookie 已保存：%s（权限 0600）", absPath(outPath)))
	}

	if opts.jsonOutput {
		payload := jsonOutput{
			Cookie:     cookieString,
			Cookies:    cookies,
			ObtainedAt: time.Now().Unix(),
		}
		payload.Nickname = extractNickname(userInfo)
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(payload); err != nil {
			return err
		}
	} else {
		fmt.Println(cookieString)
	}
	return nil
}
