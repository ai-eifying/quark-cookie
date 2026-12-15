# quark-cookie

一个用于 Linux 的简单命令行程序：使用夸克 App 扫码登录，获取夸克网盘 Cookie。

登录流程参考 [lich0821/QuarkPan](https://github.com/lich0821/QuarkPan)（MIT）的 API 扫码登录实现，但不需要安装 QuarkPan 本体，也不依赖浏览器。适合在无桌面环境的 Linux 服务器 / 容器中使用。

## 工作流程

1. 调用夸克官方登录接口获取二维码 token。
2. 在终端显示 ASCII 二维码，同时保存一份 PNG 二维码。
3. 使用夸克 App 扫码，并在手机上确认登录。
4. 轮询登录状态，拿到 `service_ticket`。
5. 用 `service_ticket` 换取 Cookie；必要时调用网盘接口补齐 `__puus`。
6. 验证 Cookie，输出 Cookie 字符串并保存到文件（默认权限 `0600`）。

## 环境要求

- Linux
- Python 3.8+
- 依赖见 `requirements.txt`：`requests`、`qrcode[pil]`

## 安装与运行

```bash
cd quark-cookie
python3 -m venv .venv
. .venv/bin/activate
python3 -m pip install -r requirements.txt
python3 quark_cookie.py
```

如果系统还没有 `venv`，Debian/Ubuntu 可以先安装：

```bash
sudo apt update
sudo apt install -y python3 python3-venv
```

也可以不创建虚拟环境，直接安装到当前用户：

```bash
python3 -m pip install --user -r requirements.txt
python3 quark_cookie.py
```

运行程序后，终端会出现二维码。用手机夸克 App 扫码并确认登录，成功后终端会输出类似：

```text
登录成功，正在换取 Cookie……
Cookie 验证成功。
Cookie 已保存：/home/user/quark-cookie/quark_cookie.txt（权限 0600）
__pus=...; __puus=...; __kps=...; __uid=...; ...
```

最后一行就是 Cookie 字符串；`quark_cookie.txt` 中保存的是同一份内容。

## 无桌面 / SSH 服务器

- 终端支持 UTF-8 时，直接扫描终端里的 ASCII 二维码即可。
- 如果终端二维码显示不完整，可以关闭终端二维码，把生成的 PNG 图片下载到本地再扫：

  ```bash
  python3 quark_cookie.py --no-ascii
  # 在另一台机器上取回二维码
  scp user@server:/path/to/quark-cookie/quark_qr.png .
  ```

- 同时关闭 ASCII 和 PNG 时，程序会打印二维码链接，可自行生成二维码：

  ```bash
  python3 quark_cookie.py --no-ascii --qr-image -
  ```

- 只需要标准输出、不写文件：

  ```bash
  python3 quark_cookie.py -o -
  ```

## 常用参数

| 参数 | 说明 |
| --- | --- |
| `--timeout SECONDS` | 等待扫码确认的超时时间，默认 300 秒 |
| `-o, --output FILE` | Cookie 保存路径，默认 `quark_cookie.txt`；用 `-` 表示不写文件 |
| `--qr-image FILE` | 二维码 PNG 保存路径，默认 `quark_qr.png`；用 `-` 表示不保存 |
| `--no-ascii` | 不在终端显示 ASCII 二维码 |
| `--json` | 以 JSON 格式输出到标准输出 |

标准输出只包含最终结果（Cookie 字符串，或在 `--json` 时为 JSON），二维码、进度、警告和错误信息都写到标准错误，方便在 shell 中重定向：

```bash
# 只取 Cookie 字符串
COOKIE="$(python3 quark_cookie.py -o - 2>/dev/null)"

# JSON 输出，并提取 cookie 字段
python3 quark_cookie.py --json -o - 2>/dev/null | jq -r .cookie
```

`--json` 输出示例：

```json
{
  "cookie": "__pus=...; __puus=...",
  "cookies": {
    "__pus": "...",
    "__puus": "..."
  },
  "obtained_at": 1797347400,
  "nickname": "..."
}
```

## 使用 Cookie

不同程序对 Cookie 的配置方式不同。通用做法是读取 `quark_cookie.txt` 的内容，填入目标程序的 Cookie 设置，或作为 HTTP 请求的 Cookie 头：

```bash
curl -s -H "Cookie: $(cat quark_cookie.txt)" \
  'https://drive-pc.quark.cn/1/clouddrive/member?pr=ucpro&fr=pc'
```

## 安全说明

- Cookie 等同于账号登录凭证，请不要发给他人、粘贴到公开网站或提交到 Git 仓库。项目已提供 `.gitignore`，会忽略 `quark_cookie.txt`、`quark_qr.png` 和 `cookies.json`。
- 程序默认以 `0600` 权限写入 Cookie 文件。请留意终端滚动历史和命令输出是否被记录到日志。
- 二维码 token 也有有效期。扫码完成后可以删除 `quark_qr.png`。
- 登录凭据会过期；如果目标程序提示未登录，重新运行本程序扫码即可。
- 本程序只通过二维码登录获取 Cookie，不接触账号密码。请使用官方夸克 App 扫码。

## 常见问题

**提示 `ModuleNotFoundError: No module named 'requests'` / `qrcode`**

先确认激活了虚拟环境，再执行：

```bash
python3 -m pip install -r requirements.txt
```

**二维码过期 / 登录超时**

重新运行程序获取新的二维码。程序收到“二维码已过期或登录被取消”时会直接退出，不会输出 Cookie。

**Cookie 验证未通过**

程序仍会输出已取得的 Cookie，并给出警告。可能是网络或代理问题、接口临时异常，或夸克调整了接口。可以检查代理环境变量（`HTTPS_PROXY` 等），或重新扫码；也可以把输出的 Cookie 放到目标程序中实测。

**终端二维码显示异常**

使用 `--no-ascii` 并扫描保存的 PNG 图片，或减少终端字体大小 / 放大终端窗口后重试。

## 说明与致谢

- 认证接口和流程参考 [lich0821/QuarkPan](https://github.com/lich0821/QuarkPan)（MIT License），并参考了其他公开的夸克扫码登录实现来处理 `__puus` 补齐。
- 夸克接口可能随时调整，本程序不保证长期可用。
- 本项目仅供学习和个人使用，使用时请遵守夸克网盘的服务条款；由此产生的风险由使用者自行承担。
