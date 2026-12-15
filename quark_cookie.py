#!/usr/bin/env python3
"""夸克网盘扫码登录，获取 Cookie。

登录流程参考 lich0821/QuarkPan（MIT）：
https://github.com/lich0821/QuarkPan

用法：
    python3 quark_cookie.py
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import uuid
from pathlib import Path
from typing import Any, Dict, Optional, Tuple
from urllib.parse import urlencode

try:
    import requests
except ImportError as exc:  # pragma: no cover - 只在缺少依赖时触发
    raise SystemExit(
        "缺少 requests，请先安装依赖：\n"
        "    python3 -m pip install -r requirements.txt"
    ) from exc

try:
    import qrcode
except ImportError as exc:  # pragma: no cover - 只在缺少依赖时触发
    raise SystemExit(
        "缺少 qrcode，请先安装依赖：\n"
        "    python3 -m pip install -r requirements.txt"
    ) from exc


CLIENT_ID = "532"
API_VERSION = "1.2"
REQUEST_TIMEOUT = 20.0
POLL_INTERVAL = 2.0

QR_TOKEN_URL = "https://uop.quark.cn/cas/ajax/getTokenForQrcodeLogin"
QR_TICKET_URL = "https://uop.quark.cn/cas/ajax/getServiceTicketByQrcodeToken"
ACCOUNT_INFO_URL = "https://pan.quark.cn/account/info"
DRIVE_BASE_URL = "https://drive-pc.quark.cn/1/clouddrive"
MEMBER_URL = DRIVE_BASE_URL + "/member"

USER_AGENT = (
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
)
BASE_HEADERS = {
    "User-Agent": USER_AGENT,
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9",
    "Referer": "https://pan.quark.cn/",
}
API_HEADERS = {
    "Origin": "https://pan.quark.cn",
    "Referer": "https://pan.quark.cn/",
}

# 夸克网盘常用的关键 Cookie。__pus/__puus 是核心凭证，
# __kps/__uid 也是 QuarkPan 判断登录状态时检查的字段。
REQUIRED_COOKIES = ("__pus", "__kps", "__uid")


class LoginError(RuntimeError):
    """登录流程失败。"""


def eprint(message: str = "") -> None:
    """把普通提示写到 stderr，保持 stdout 只输出 Cookie。"""
    print(message, file=sys.stderr)


def fetch_qr(session: requests.Session) -> Tuple[str, str]:
    """获取二维码 token 和二维码内容。"""
    params = {
        "client_id": CLIENT_ID,
        "v": API_VERSION,
        "request_id": str(uuid.uuid4()),
    }
    try:
        response = session.get(QR_TOKEN_URL, params=params, timeout=REQUEST_TIMEOUT)
        response.raise_for_status()
        payload = response.json()
    except requests.RequestException as exc:
        raise LoginError(f"获取登录二维码失败：{exc}") from exc
    except ValueError as exc:
        raise LoginError("获取登录二维码失败：接口返回的不是有效 JSON") from exc

    if not isinstance(payload, dict) or payload.get("status") != 2000000:
        message = payload.get("message", "未知错误") if isinstance(payload, dict) else "响应格式异常"
        status = payload.get("status") if isinstance(payload, dict) else "?"
        raise LoginError(f"获取登录二维码失败：{message} (status={status})")

    try:
        token = payload["data"]["members"]["token"]
    except (KeyError, TypeError) as exc:
        raise LoginError("登录二维码响应中缺少 token") from exc
    if not token:
        raise LoginError("登录二维码 token 为空")

    # 与 QuarkPan 使用的二维码地址一致。
    qr_url = "https://su.quark.cn/4_eMHBJ?" + urlencode(
        {
            "token": token,
            "client_id": CLIENT_ID,
            "ssb": "weblogin",
            "uc_param_str": "",
            "uc_biz_str": "S:custom|OPT:SAREA@0|OPT:IMMERSIVE@1|OPT:BACK_BTN_STYLE@0",
        }
    )
    return token, qr_url


def make_qr(qr_url: str) -> "qrcode.QRCode":
    qr = qrcode.QRCode(
        error_correction=qrcode.constants.ERROR_CORRECT_L,
        box_size=10,
        border=2,
    )
    qr.add_data(qr_url)
    qr.make(fit=True)
    return qr


def save_qr_image(qr: "qrcode.QRCode", qr_url: str, path: Path) -> bool:
    """保存二维码 PNG，失败时返回 False（仍可继续等待扫码）。"""
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        image = qr.make_image(fill_color="black", back_color="white")
        image.save(str(path))
        try:
            os.chmod(path, 0o600)
        except OSError:
            pass
        return True
    except Exception as exc:  # Pillow/文件系统错误都不应中断登录
        eprint(f"警告：保存二维码图片失败：{exc}")
        eprint(f"二维码内容：{qr_url}")
        return False


def wait_for_ticket(session: requests.Session, token: str, timeout: int) -> str:
    """轮询扫码状态，成功后返回 service_ticket。"""
    deadline = time.monotonic() + timeout
    last_network_error: Optional[str] = None
    last_status_message: Optional[str] = None

    while True:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise LoginError(f"登录超时：{timeout} 秒内未在夸克 App 中确认登录")

        params = {
            "client_id": CLIENT_ID,
            "v": API_VERSION,
            "token": token,
            "request_id": str(uuid.uuid4()),
        }
        try:
            response = session.get(
                QR_TICKET_URL,
                params=params,
                timeout=min(REQUEST_TIMEOUT, max(1.0, remaining)),
            )
            response.raise_for_status()
            payload = response.json()
        except (requests.RequestException, ValueError) as exc:
            message = str(exc)
            if message != last_network_error:
                eprint(f"检查登录状态失败，正在重试：{message}")
                last_network_error = message
            time.sleep(min(POLL_INTERVAL, max(0.0, remaining)))
            continue

        last_network_error = None
        if not isinstance(payload, dict):
            eprint("登录状态响应格式异常，正在重试……")
            time.sleep(min(POLL_INTERVAL, max(0.0, remaining)))
            continue

        status = payload.get("status")
        message = str(payload.get("message", ""))

        if status == 2000000:
            try:
                ticket = payload["data"]["members"]["service_ticket"]
            except (KeyError, TypeError):
                ticket = None
            if ticket:
                return ticket
            eprint("服务端返回登录成功，但尚未取得 service_ticket，正在重试……")
        elif status in (50004002, 50004003, 50004004):
            raise LoginError("二维码已过期或登录被取消，请重新运行本程序")
        elif status != 50004001:
            # 未覆盖的状态码不直接判失败，按 QuarkPan 的做法继续等待。
            status_text = f"{message or '等待中'} (status={status})"
            if status_text != last_status_message:
                eprint(f"登录状态：{status_text}")
                last_status_message = status_text

        time.sleep(min(POLL_INTERVAL, max(0.0, remaining)))


def collect_quark_cookies(session: requests.Session) -> Dict[str, str]:
    """从会话中收集 quark.cn 域下的所有 Cookie。"""
    cookies: Dict[str, str] = {}
    for cookie in session.cookies:
        domain = cookie.domain or ""
        if "quark.cn" in domain and cookie.value:
            cookies[cookie.name] = cookie.value
    return cookies


def format_cookie_string(cookies: Dict[str, str]) -> str:
    return "; ".join(f"{name}={value}" for name, value in cookies.items() if value)


def parse_cookie_string(cookie_string: str) -> Dict[str, str]:
    cookies: Dict[str, str] = {}
    for pair in cookie_string.split(";"):
        if "=" not in pair:
            continue
        name, value = pair.split("=", 1)
        name = name.strip()
        value = value.strip()
        if name and value:
            cookies[name] = value
    return cookies


def exchange_cookie(
    session: requests.Session, ticket: str
) -> Tuple[Dict[str, str], Optional[Dict[str, Any]]]:
    """用 service_ticket 换取登录 Cookie 和用户信息。"""
    try:
        response = session.get(
            ACCOUNT_INFO_URL,
            params={"st": ticket, "lw": "scan"},
            timeout=REQUEST_TIMEOUT,
        )
        response.raise_for_status()
    except requests.RequestException as exc:
        raise LoginError(f"使用 service_ticket 获取 Cookie 失败：{exc}") from exc

    user_info: Optional[Dict[str, Any]] = None
    try:
        data = response.json()
        if isinstance(data, dict):
            user_info = data
    except ValueError:
        # 该接口有时返回跳转后的网页，只要 Cookie 已写入会话即可。
        pass

    cookies = collect_quark_cookies(session)
    if not cookies:
        raise LoginError("扫码登录成功，但未从响应中取得 Cookie")

    if "__puus" not in cookies:
        cookies = enrich_cookies(cookies)

    if "__pus" not in cookies and "__puus" not in cookies:
        raise LoginError("未取得有效的夸克 Cookie（缺少 __pus/__puus）")

    missing = [name for name in REQUIRED_COOKIES if name not in cookies]
    if missing:
        eprint("警告：Cookie 中缺少常用字段：" + ", ".join(missing))
    if "__puus" not in cookies:
        eprint("警告：Cookie 中缺少 __puus，部分接口可能无法调用")

    return cookies, user_info


def enrich_cookies(cookies: Dict[str, str]) -> Dict[str, str]:
    """账号接口未返回 __puus 时，调用 drive-pc 接口补齐。"""
    extra = requests.Session()
    extra.headers.update(BASE_HEADERS)
    for name, value in cookies.items():
        extra.cookies.set(name, value, domain=".quark.cn", path="/")

    endpoints = (
        (DRIVE_BASE_URL + "/config", {"pr": "ucpro", "fr": "pc"}),
        (
            DRIVE_BASE_URL + "/file/sort",
            {
                "pr": "ucpro",
                "fr": "pc",
                "pdir_fid": "0",
                "_page": "1",
                "_size": "1",
                "_fetch_total": "0",
                "_fetch_sub_dirs": "0",
            },
        ),
    )

    for url, params in endpoints:
        try:
            extra.get(url, params=params, headers=API_HEADERS, timeout=REQUEST_TIMEOUT)
        except requests.RequestException as exc:
            eprint(f"补充登录 Cookie 失败（继续尝试）：{exc}")

        # 用会话中的最新值覆盖旧值，以便拿到刚刷新的 Cookie。
        cookies.update(collect_quark_cookies(extra))
        if "__puus" in cookies:
            break

    return cookies


def verify_cookie(cookie_string: str) -> Tuple[bool, str]:
    """调用网盘接口验证 Cookie 是否可用。验证失败只警告，不丢弃 Cookie。"""
    try:
        response = requests.get(
            MEMBER_URL,
            params={"pr": "ucpro", "fr": "pc", "uc_param_str": ""},
            headers={**BASE_HEADERS, **API_HEADERS, "Cookie": cookie_string},
            timeout=REQUEST_TIMEOUT,
        )
    except requests.RequestException as exc:
        return False, str(exc)

    if response.status_code == 401:
        return False, "HTTP 401（未登录或 Cookie 无效）"
    try:
        payload = response.json()
    except ValueError:
        if response.status_code == 200:
            return True, ""
        return False, f"HTTP {response.status_code}"

    if response.status_code == 200 and isinstance(payload, dict) and payload.get("code") == 0:
        return True, ""
    message = payload.get("message", "") if isinstance(payload, dict) else ""
    if message:
        return False, message
    return False, f"HTTP {response.status_code}"


def save_cookie_file(path: Path, cookie_string: str) -> None:
    """以 0600 权限保存 Cookie。"""
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        fd = os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(cookie_string + "\n")
        os.chmod(path, 0o600)
    except OSError as exc:
        raise LoginError(f"保存 Cookie 到 {path} 失败：{exc}") from exc


def parse_args(argv: Optional[list] = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="夸克网盘扫码登录并获取 Cookie",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "示例：\n"
            "  python3 quark_cookie.py\n"
            "  python3 quark_cookie.py -o /tmp/quark.txt --no-ascii\n"
            "  python3 quark_cookie.py --qr-image /tmp/quark_qr.png --json"
        ),
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=300,
        metavar="SECONDS",
        help="等待扫码确认的超时秒数（默认：300）",
    )
    parser.add_argument(
        "-o",
        "--output",
        default="quark_cookie.txt",
        metavar="FILE",
        help="Cookie 保存路径（默认：quark_cookie.txt；用 - 表示不保存）",
    )
    parser.add_argument(
        "--qr-image",
        default="quark_qr.png",
        metavar="FILE",
        help="二维码 PNG 保存路径（默认：quark_qr.png；用 - 表示不保存）",
    )
    parser.add_argument(
        "--no-ascii",
        action="store_true",
        help="不在终端显示 ASCII 二维码（适合配合 --qr-image 使用）",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="以 JSON 格式输出到 stdout（包含 cookie、cookies、obtained_at）",
    )
    return parser.parse_args(argv)


def main(argv: Optional[list] = None) -> int:
    args = parse_args(argv)
    if args.timeout < 1:
        eprint("错误：--timeout 必须大于 0")
        return 2

    session = requests.Session()
    session.headers.update(BASE_HEADERS)

    try:
        token, qr_url = fetch_qr(session)
        qr = make_qr(qr_url)

        if not args.no_ascii:
            eprint("请使用夸克 App 扫描下面的二维码，并在手机上确认登录：")
            eprint()
            try:
                qr.print_ascii(out=sys.stderr, invert=True)
            except (UnicodeEncodeError, OSError) as exc:
                eprint(f"警告：终端无法显示二维码（{exc}）")
                eprint(f"二维码内容：{qr_url}")
            eprint()
        else:
            eprint("请使用夸克 App 扫描二维码，并在手机上确认登录。")

        image_path: Optional[Path] = None
        if args.qr_image != "-":
            image_path = Path(args.qr_image).expanduser()
            if save_qr_image(qr, qr_url, image_path):
                eprint(f"二维码已保存：{image_path.resolve()}")
        if args.no_ascii and image_path is None:
            eprint(f"二维码内容：{qr_url}")

        eprint(f"等待扫码确认（最长 {args.timeout} 秒，按 Ctrl+C 取消）……")
        ticket = wait_for_ticket(session, token, args.timeout)

        eprint("登录成功，正在换取 Cookie……")
        cookies, user_info = exchange_cookie(session, ticket)
        cookie_string = format_cookie_string(cookies)

        ok, detail = verify_cookie(cookie_string)
        if ok:
            eprint("Cookie 验证成功。")
        else:
            eprint(f"警告：Cookie 验证未通过（{detail}），仍会输出结果，请在目标程序中确认。")

        saved_path: Optional[Path] = None
        if args.output != "-":
            saved_path = Path(args.output).expanduser()
            save_cookie_file(saved_path, cookie_string)
            eprint(f"Cookie 已保存：{saved_path.resolve()}（权限 0600）")

        if args.json:
            payload: Dict[str, Any] = {
                "cookie": cookie_string,
                "cookies": cookies,
                "obtained_at": int(time.time()),
            }
            nickname = extract_nickname(user_info)
            if nickname:
                payload["nickname"] = nickname
            print(json.dumps(payload, ensure_ascii=False, indent=2))
        else:
            print(cookie_string)

        return 0
    except LoginError as exc:
        eprint(f"错误：{exc}")
        return 1
    except KeyboardInterrupt:
        eprint("\n已取消。")
        return 130


def extract_nickname(user_info: Optional[Dict[str, Any]]) -> str:
    if not isinstance(user_info, dict):
        return ""
    data = user_info.get("data")
    if not isinstance(data, dict):
        data = user_info
    for key in ("nickname", "nickName", "nick_name", "name"):
        value = data.get(key)
        if isinstance(value, str) and value:
            return value
    return ""


if __name__ == "__main__":
    sys.exit(main())
