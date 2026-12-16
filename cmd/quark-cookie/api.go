package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	clientID       = "532"
	apiVersion     = "1.2"
	requestTimeout = 20 * time.Second
	pollInterval   = 2 * time.Second

	qrTokenURL  = "https://uop.quark.cn/cas/ajax/getTokenForQrcodeLogin"
	qrTicketURL = "https://uop.quark.cn/cas/ajax/getServiceTicketByQrcodeToken"
	accountURL  = "https://pan.quark.cn/account/info"
	driveBase   = "https://drive-pc.quark.cn/1/clouddrive"
	memberURL   = driveBase + "/member"

	qrBaseURL = "https://su.quark.cn/4_eMHBJ"

	userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
)

// REQUIRED_COOKIES 中的字段是夸克网盘常用的关键 Cookie。
// __pus/__puus 是核心凭证，__kps/__uid 是 QuarkPan 判断登录状态时会检查的字段。
var requiredCookies = []string{"__pus", "__kps", "__uid"}

type loginError struct {
	msg string
}

func (e *loginError) Error() string { return e.msg }

func loginErrorf(format string, args ...any) error {
	return &loginError{msg: fmt.Sprintf(format, args...)}
}

func eprint(message string) {
	fmt.Fprintln(os.Stderr, message)
}

type session struct {
	client *http.Client
	jar    *cookiejar.Jar
}

func newSession() *session {
	jar, _ := cookiejar.New(nil)
	return &session{client: newHTTPClient(jar), jar: jar}
}

func baseHeaders() map[string]string {
	return map[string]string{
		"User-Agent":      userAgent,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9",
		"Referer":         "https://pan.quark.cn/",
	}
}

func apiHeaders() map[string]string {
	headers := baseHeaders()
	headers["Origin"] = "https://pan.quark.cn"
	headers["Referer"] = "https://pan.quark.cn/"
	return headers
}

// doGet 执行 GET 请求并返回状态码与响应体。只有网络/超时/读取出错才返回 error，
// HTTP 4xx/5xx 由调用方按需处理（与 Python requests 的行为对应）。
func doGet(ctx context.Context, client *http.Client, rawURL string, params url.Values, timeout time.Duration, headers map[string]string) (int, []byte, error) {
	target := rawURL
	if encoded := params.Encode(); encoded != "" {
		target += "?" + encoded
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func statusError(status int) error {
	return fmt.Errorf("HTTP %d", status)
}

// decodeJSON 严格解析 JSON（与 Python response.json() 类似），数字保留为 json.Number。
func decodeJSON(body []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("JSON 尾部存在多余内容")
	}
	return value, nil
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func jsonInt(value any) (int64, bool) {
	switch v := value.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
		if f, err := v.Float64(); err == nil && f == math.Trunc(f) {
			return int64(f), true
		}
	case float64:
		if v == math.Trunc(v) {
			return int64(v), true
		}
	case int64:
		return v, true
	case int:
		return int64(v), true
	}
	return 0, false
}

// pyString 模拟 Python 中 str(value) 的结果，用于状态文本与错误信息。
func pyString(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "True"
		}
		return "False"
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func nestedValue(value any, keys ...string) (any, bool) {
	current := value
	for _, key := range keys {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = obj[key]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func valueToTokenString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case nil:
		return "", true
	}
	return "", false
}

func buildQRURL(token string) string {
	parts := [][2]string{
		{"token", token},
		{"client_id", clientID},
		{"ssb", "weblogin"},
		{"uc_param_str", ""},
		{"uc_biz_str", "S:custom|OPT:SAREA@0|OPT:IMMERSIVE@1|OPT:BACK_BTN_STYLE@0"},
	}
	var builder strings.Builder
	builder.WriteString(qrBaseURL)
	builder.WriteByte('?')
	for i, part := range parts {
		if i > 0 {
			builder.WriteByte('&')
		}
		builder.WriteString(url.QueryEscape(part[0]))
		builder.WriteByte('=')
		builder.WriteString(url.QueryEscape(part[1]))
	}
	return builder.String()
}

// fetchQR 获取二维码 token 和二维码内容。
func fetchQR(ctx context.Context, s *session) (string, string, error) {
	params := url.Values{}
	params.Set("client_id", clientID)
	params.Set("v", apiVersion)
	params.Set("request_id", newUUID())

	status, body, err := doGet(ctx, s.client, qrTokenURL, params, requestTimeout, baseHeaders())
	if err != nil {
		return "", "", loginErrorf("获取登录二维码失败：%v", err)
	}
	if status >= 400 {
		return "", "", loginErrorf("获取登录二维码失败：%v", statusError(status))
	}

	payload, err := decodeJSON(body)
	if err != nil {
		return "", "", loginErrorf("获取登录二维码失败：接口返回的不是有效 JSON")
	}
	obj, ok := payload.(map[string]any)
	if !ok {
		return "", "", loginErrorf("获取登录二维码失败：响应格式异常 (status=?)")
	}

	statusVal, hasStatus := obj["status"]
	code, statusOK := jsonInt(statusVal)
	if !hasStatus || !statusOK || code != 2000000 {
		message := "未知错误"
		if v, exists := obj["message"]; exists {
			message = pyString(v)
		}
		statusText := "?"
		if hasStatus {
			if statusOK {
				statusText = strconv.FormatInt(code, 10)
			} else {
				statusText = pyString(statusVal)
			}
		}
		return "", "", loginErrorf("获取登录二维码失败：%s (status=%s)", message, statusText)
	}

	tokenVal, found := nestedValue(obj, "data", "members", "token")
	if !found {
		return "", "", loginErrorf("登录二维码响应中缺少 token")
	}
	token, ok := valueToTokenString(tokenVal)
	if !ok {
		return "", "", loginErrorf("登录二维码响应中缺少 token")
	}
	if token == "" {
		return "", "", loginErrorf("登录二维码 token 为空")
	}
	return token, buildQRURL(token), nil
}

// waitForTicket 轮询扫码状态，成功后返回 service_ticket。
func waitForTicket(ctx context.Context, s *session, token string, timeoutSeconds int) (string, error) {
	// 限制在 10 年内，避免 32 位平台上 time.Duration 溢出。
	const maxTimeoutSeconds = 10 * 365 * 24 * 3600
	seconds := timeoutSeconds
	if seconds > maxTimeoutSeconds {
		seconds = maxTimeoutSeconds
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)

	lastNetworkError := ""
	hasLastNetworkError := false
	lastStatusMessage := ""
	hasLastStatusMessage := false

	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", loginErrorf("登录超时：%d 秒内未在夸克 App 中确认登录", timeoutSeconds)
		}

		params := url.Values{}
		params.Set("client_id", clientID)
		params.Set("v", apiVersion)
		params.Set("token", token)
		params.Set("request_id", newUUID())

		reqTimeout := requestTimeout
		if remaining < reqTimeout {
			reqTimeout = remaining
		}
		if reqTimeout < time.Second {
			reqTimeout = time.Second
		}

		status, body, err := doGet(ctx, s.client, qrTicketURL, params, reqTimeout, baseHeaders())
		if err == nil && status >= 400 {
			err = statusError(status)
		}

		if err == nil {
			payload, jsonErr := decodeJSON(body)
			if jsonErr != nil {
				err = jsonErr
			} else {
				obj, isObject := payload.(map[string]any)
				if !isObject {
					eprint("登录状态响应格式异常，正在重试……")
					if sleepErr := sleepCtx(ctx, sleepDuration(remaining)); sleepErr != nil {
						return "", sleepErr
					}
					continue
				}

				ticket, done, statusErr := interpretTicketStatus(obj, &lastStatusMessage, &hasLastStatusMessage)
				if statusErr != nil {
					return "", statusErr
				}
				if done {
					return ticket, nil
				}
				if sleepErr := sleepCtx(ctx, sleepDuration(remaining)); sleepErr != nil {
					return "", sleepErr
				}
				continue
			}
		}

		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		message := err.Error()
		if !hasLastNetworkError || message != lastNetworkError {
			eprint("检查登录状态失败，正在重试：" + message)
			lastNetworkError = message
			hasLastNetworkError = true
		}
		if sleepErr := sleepCtx(ctx, sleepDuration(remaining)); sleepErr != nil {
			return "", sleepErr
		}
	}
}

func sleepDuration(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	if remaining < pollInterval {
		return remaining
	}
	return pollInterval
}

func sleepCtx(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func interpretTicketStatus(obj map[string]any, lastStatusMessage *string, hasLastStatus *bool) (string, bool, error) {
	statusVal, hasStatus := obj["status"]
	code, statusOK := jsonInt(statusVal)

	if statusOK && code == 2000000 {
		if value, ok := nestedValue(obj, "data", "members", "service_ticket"); ok {
			if ticket, ok := valueToTokenString(value); ok && ticket != "" {
				return ticket, true, nil
			}
		}
		eprint("服务端返回登录成功，但尚未取得 service_ticket，正在重试……")
		return "", false, nil
	}

	if statusOK && (code == 50004002 || code == 50004003 || code == 50004004) {
		return "", false, loginErrorf("二维码已过期或登录被取消，请重新运行本程序")
	}

	if !(statusOK && code == 50004001) {
		message := ""
		if value, exists := obj["message"]; exists {
			message = pyString(value)
		}
		label := message
		if label == "" {
			label = "等待中"
		}
		statusText := fmt.Sprintf("%s (status=%s)", label, statusDisplay(statusVal, hasStatus, statusOK, code))
		if !*hasLastStatus || statusText != *lastStatusMessage {
			eprint("登录状态：" + statusText)
			*lastStatusMessage = statusText
			*hasLastStatus = true
		}
	}
	return "", false, nil
}

func statusDisplay(value any, present, isInt bool, code int64) string {
	if !present {
		return "None"
	}
	if isInt {
		return strconv.FormatInt(code, 10)
	}
	return pyString(value)
}

func quarkCookieURLs() []string {
	return []string{
		"https://quark.cn/",
		"https://pan.quark.cn/",
		"https://uop.quark.cn/",
		"https://drive-pc.quark.cn/",
		"https://drive.quark.cn/",
		"https://su.quark.cn/",
	}
}

// collectQuarkCookies 从会话中收集 quark.cn 域下的所有 Cookie。
func collectQuarkCookies(jar *cookiejar.Jar) map[string]string {
	cookies := map[string]string{}
	for _, rawURL := range quarkCookieURLs() {
		u, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		for _, cookie := range jar.Cookies(u) {
			// Go 的 cookiejar 在 Cookies() 中不返回 Domain/Path；这里查询的本来就是
			// quark.cn 下的 URL，Jar 已按域/路径过滤，因此直接收集即可。
			if cookie.Value != "" {
				cookies[cookie.Name] = cookie.Value
			}
		}
	}
	return cookies
}

func seedCookies(jar *cookiejar.Jar, cookies map[string]string) {
	base, _ := url.Parse("https://quark.cn/")
	values := make([]*http.Cookie, 0, len(cookies))
	for name, value := range cookies {
		values = append(values, &http.Cookie{
			Name:   name,
			Value:  value,
			Domain: ".quark.cn",
			Path:   "/",
		})
	}
	jar.SetCookies(base, values)
}

// exchangeCookie 用 service_ticket 换取登录 Cookie 和用户信息。
func exchangeCookie(ctx context.Context, s *session, ticket string) (map[string]string, map[string]any, error) {
	params := url.Values{}
	params.Set("st", ticket)
	params.Set("lw", "scan")

	status, body, err := doGet(ctx, s.client, accountURL, params, requestTimeout, baseHeaders())
	if err != nil {
		return nil, nil, loginErrorf("使用 service_ticket 获取 Cookie 失败：%v", err)
	}
	if status >= 400 {
		return nil, nil, loginErrorf("使用 service_ticket 获取 Cookie 失败：%v", statusError(status))
	}

	var userInfo map[string]any
	if parsed, jsonErr := decodeJSON(body); jsonErr == nil {
		if obj, ok := parsed.(map[string]any); ok {
			userInfo = obj
		}
	}

	cookies := collectQuarkCookies(s.jar)
	if len(cookies) == 0 {
		return nil, nil, loginErrorf("扫码登录成功，但未从响应中取得 Cookie")
	}

	if cookies["__puus"] == "" {
		cookies, err = enrichCookies(ctx, cookies)
		if err != nil {
			return nil, nil, err
		}
	}

	if cookies["__pus"] == "" && cookies["__puus"] == "" {
		return nil, nil, loginErrorf("未取得有效的夸克 Cookie（缺少 __pus/__puus）")
	}

	missing := make([]string, 0, len(requiredCookies))
	for _, name := range requiredCookies {
		if cookies[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		eprint("警告：Cookie 中缺少常用字段：" + strings.Join(missing, ", "))
	}
	if cookies["__puus"] == "" {
		eprint("警告：Cookie 中缺少 __puus，部分接口可能无法调用")
	}

	return cookies, userInfo, nil
}

// enrichCookies 账号接口未返回 __puus 时，调用 drive-pc 接口补齐。
func enrichCookies(ctx context.Context, cookies map[string]string) (map[string]string, error) {
	jar, _ := cookiejar.New(nil)
	client := newHTTPClient(jar)
	seedCookies(jar, cookies)

	type endpoint struct {
		url    string
		params url.Values
	}
	configParams := url.Values{}
	configParams.Set("pr", "ucpro")
	configParams.Set("fr", "pc")

	sortParams := url.Values{}
	sortParams.Set("pr", "ucpro")
	sortParams.Set("fr", "pc")
	sortParams.Set("pdir_fid", "0")
	sortParams.Set("_page", "1")
	sortParams.Set("_size", "1")
	sortParams.Set("_fetch_total", "0")
	sortParams.Set("_fetch_sub_dirs", "0")

	endpoints := []endpoint{
		{driveBase + "/config", configParams},
		{driveBase + "/file/sort", sortParams},
	}

	for _, ep := range endpoints {
		if _, _, err := doGet(ctx, client, ep.url, ep.params, requestTimeout, apiHeaders()); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			eprint("补充登录 Cookie 失败（继续尝试）：" + err.Error())
		}
		for name, value := range collectQuarkCookies(jar) {
			cookies[name] = value
		}
		if cookies["__puus"] != "" {
			break
		}
	}
	return cookies, nil
}

// verifyCookie 调用网盘接口验证 Cookie 是否可用。验证失败只警告，不丢弃 Cookie。
func verifyCookie(ctx context.Context, cookieString string) (bool, string, error) {
	headers := apiHeaders()
	headers["Cookie"] = cookieString

	params := url.Values{}
	params.Set("pr", "ucpro")
	params.Set("fr", "pc")
	params.Set("uc_param_str", "")

	client := newHTTPClient(nil)
	status, body, err := doGet(ctx, client, memberURL, params, requestTimeout, headers)
	if err != nil {
		if ctx.Err() != nil {
			return false, "", ctx.Err()
		}
		return false, err.Error(), nil
	}
	if status == 401 {
		return false, "HTTP 401（未登录或 Cookie 无效）", nil
	}

	parsed, jsonErr := decodeJSON(body)
	if jsonErr != nil {
		if status == 200 {
			return true, "", nil
		}
		return false, fmt.Sprintf("HTTP %d", status), nil
	}

	if status == 200 {
		if obj, ok := parsed.(map[string]any); ok {
			if code, ok := jsonInt(obj["code"]); ok && code == 0 {
				return true, "", nil
			}
		}
	}

	message := ""
	if obj, ok := parsed.(map[string]any); ok {
		if value, exists := obj["message"]; exists {
			message = pyString(value)
		}
	}
	if message != "" {
		return false, message, nil
	}
	return false, fmt.Sprintf("HTTP %d", status), nil
}

func saveCookieFile(path, cookieString string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return loginErrorf("保存 Cookie 到 %s 失败：%v", path, err)
	}
	fd, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return loginErrorf("保存 Cookie 到 %s 失败：%v", path, err)
	}
	if _, err := fd.WriteString(cookieString + "\n"); err != nil {
		_ = fd.Close()
		return loginErrorf("保存 Cookie 到 %s 失败：%v", path, err)
	}
	if err := fd.Close(); err != nil {
		return loginErrorf("保存 Cookie 到 %s 失败：%v", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return loginErrorf("保存 Cookie 到 %s 失败：%v", path, err)
	}
	return nil
}

func formatCookieString(cookies map[string]string) string {
	names := make([]string, 0, len(cookies))
	for name, value := range cookies {
		if value != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+"="+cookies[name])
	}
	return strings.Join(parts, "; ")
}

func extractNickname(userInfo map[string]any) string {
	if userInfo == nil {
		return ""
	}
	data := userInfo
	if nested, ok := userInfo["data"].(map[string]any); ok {
		data = nested
	}
	for _, key := range []string{"nickname", "nickName", "nick_name", "name"} {
		if value, ok := data[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}
