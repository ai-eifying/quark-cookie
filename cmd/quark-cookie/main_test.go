package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseArgsDefaults(t *testing.T) {
	opts, err := parseArgs(nil)
	if err != nil {
		t.Fatalf("parseArgs(nil) error: %v", err)
	}
	if opts.timeout != 300 || opts.output != "quark_cookie.txt" || opts.qrImage != "quark_qr.png" {
		t.Fatalf("unexpected defaults: %+v", opts)
	}
	if opts.noASCII || opts.jsonOutput {
		t.Fatalf("unexpected boolean defaults: %+v", opts)
	}
}

func TestParseArgsFlags(t *testing.T) {
	opts, err := parseArgs([]string{"--timeout", "45", "-o", "-", "--qr-image=/tmp/q.png", "--no-ascii", "--json"})
	if err != nil {
		t.Fatalf("parseArgs error: %v", err)
	}
	if opts.timeout != 45 || opts.output != "-" || opts.qrImage != "/tmp/q.png" || !opts.noASCII || !opts.jsonOutput {
		t.Fatalf("unexpected options: %+v", opts)
	}

	opts, err = parseArgs([]string{"--output=out.txt", "-otxt2.txt", "--timeout=7"})
	if err != nil {
		t.Fatalf("parseArgs error: %v", err)
	}
	if opts.timeout != 7 || opts.output != "txt2.txt" {
		t.Fatalf("unexpected options: %+v", opts)
	}

	if _, err := parseArgs([]string{"--help"}); !errors.Is(err, errHelp) {
		t.Fatalf("expected help error, got %v", err)
	}
}

func TestParseArgsErrors(t *testing.T) {
	cases := [][]string{
		{"--unknown"},
		{"extra"},
		{"--timeout"},
		{"--timeout", "abc"},
		{"-o"},
		{"--", "extra"},
	}
	for _, args := range cases {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%q) expected error", args)
		}
	}
}

func TestBuildQRURL(t *testing.T) {
	got := buildQRURL("tok")
	const wantPrefix = "https://su.quark.cn/4_eMHBJ?token=tok&client_id=532&ssb=weblogin&uc_param_str=&uc_biz_str="
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("unexpected QR URL prefix: %s", got)
	}
	if !strings.Contains(got, "S%3Acustom%7COPT%3ASAREA%400%7COPT%3AIMMERSIVE%401") {
		t.Fatalf("uc_biz_str not encoded like Python urlencode: %s", got)
	}
}

func TestFormatCookieString(t *testing.T) {
	got := formatCookieString(map[string]string{"__puus": "b", "__pus": "a", "__kps": "c", "empty": ""})
	if got != "__kps=c; __pus=a; __puus=b" {
		t.Fatalf("unexpected cookie string: %s", got)
	}
}

func TestQRMatrixAndASCII(t *testing.T) {
	qr, err := makeQR("https://example.com/test")
	if err != nil {
		t.Fatalf("makeQR error: %v", err)
	}
	matrix := qrMatrix(qr, qrBorder)
	if len(matrix) != len(matrix[0]) {
		t.Fatalf("matrix is not square")
	}
	if len(matrix) <= 2*qrBorder {
		t.Fatalf("matrix too small: %d", len(matrix))
	}
	for y := 0; y < qrBorder; y++ {
		for x := range matrix[y] {
			if matrix[y][x] || matrix[len(matrix)-1-y][x] {
				t.Fatalf("border is not light at (%d,%d)", x, y)
			}
			if matrix[x][y] || matrix[x][len(matrix)-1-y] {
				t.Fatalf("border is not light at (%d,%d)", y, x)
			}
		}
	}

	ascii := renderASCII(matrix)
	lines := strings.Split(strings.TrimSuffix(ascii, "\n"), "\n")
	if len(lines) != (len(matrix)+1)/2 {
		t.Fatalf("unexpected ASCII line count: %d", len(lines))
	}
	for _, line := range lines {
		if len([]rune(line)) != len(matrix) {
			t.Fatalf("unexpected ASCII line width: %d", len([]rune(line)))
		}
	}
	if !strings.Contains(ascii, "█") {
		t.Fatalf("ASCII output does not contain QR blocks")
	}
}

func TestQRPNG(t *testing.T) {
	qr, err := makeQR("https://example.com/test")
	if err != nil {
		t.Fatalf("makeQR error: %v", err)
	}
	matrix := qrMatrix(qr, qrBorder)
	data, err := qrPNG(matrix, qrBox)
	if err != nil {
		t.Fatalf("qrPNG error: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("PNG decode error: %v", err)
	}
	wantSize := len(matrix) * qrBox
	if img.Bounds().Dx() != wantSize || img.Bounds().Dy() != wantSize {
		t.Fatalf("unexpected PNG size: %v want %d", img.Bounds(), wantSize)
	}
}

func TestSaveCookieFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "quark_cookie.txt")
	const cookie = "__pus=a; __puus=b"
	if err := saveCookieFile(path, cookie); err != nil {
		t.Fatalf("saveCookieFile error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cookie file: %v", err)
	}
	if string(data) != cookie+"\n" {
		t.Fatalf("unexpected file content: %q", string(data))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("unexpected permissions: %o", info.Mode().Perm())
		}
	}
}

func TestCollectQuarkCookies(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	seedCookies(jar, map[string]string{"__pus": "pus", "__uid": "uid"})

	base, _ := url.Parse("https://uop.quark.cn/")
	jar.SetCookies(base, []*http.Cookie{{Name: "uop_only", Value: "1", Path: "/"}})

	cookies := collectQuarkCookies(jar)
	for name, want := range map[string]string{"__pus": "pus", "__uid": "uid", "uop_only": "1"} {
		if cookies[name] != want {
			t.Errorf("cookie %s = %q, want %q (all: %v)", name, cookies[name], want, cookies)
		}
	}
}

func TestExtractNickname(t *testing.T) {
	if got := extractNickname(map[string]any{"data": map[string]any{"nickname": "小明"}}); got != "小明" {
		t.Fatalf("unexpected nickname: %q", got)
	}
	if got := extractNickname(map[string]any{"nickName": "Alice"}); got != "Alice" {
		t.Fatalf("unexpected nickname: %q", got)
	}
	if got := extractNickname(map[string]any{"data": "oops"}); got != "" {
		t.Fatalf("unexpected nickname: %q", got)
	}
	if got := extractNickname(nil); got != "" {
		t.Fatalf("unexpected nickname: %q", got)
	}
}

func jsonNumber(s string) json.Number { return json.Number(s) }

func TestInterpretTicketStatus(t *testing.T) {
	var last string
	var has bool

	success := map[string]any{
		"status": jsonNumber("2000000"),
		"data":   map[string]any{"members": map[string]any{"service_ticket": "ticket-1"}},
	}
	ticket, done, err := interpretTicketStatus(success, &last, &has)
	if err != nil || !done || ticket != "ticket-1" {
		t.Fatalf("success status: ticket=%q done=%v err=%v", ticket, done, err)
	}

	expired := map[string]any{"status": jsonNumber("50004002")}
	if _, _, err := interpretTicketStatus(expired, &last, &has); err == nil {
		t.Fatalf("expected expired error")
	}

	waiting := map[string]any{"status": jsonNumber("50004001")}
	if ticket, done, err := interpretTicketStatus(waiting, &last, &has); err != nil || done || ticket != "" {
		t.Fatalf("waiting status: ticket=%q done=%v err=%v", ticket, done, err)
	}
	if has {
		t.Fatalf("50004001 should not print a status message")
	}
}

func TestFallbackDNSServersIncludesPublic(t *testing.T) {
	servers := fallbackDNSServers()
	for _, want := range []string{"223.5.5.5:53", "119.29.29.29:53", "8.8.8.8:53", "1.1.1.1:53"} {
		found := false
		for _, got := range servers {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("fallback DNSServers missing %s: %v", want, servers)
		}
	}
}

func TestPyString(t *testing.T) {
	if got := pyString(nil); got != "None" {
		t.Errorf("pyString(nil) = %q", got)
	}
	if got := pyString(true); got != "True" {
		t.Errorf("pyString(true) = %q", got)
	}
	if got := pyString("x"); got != "x" {
		t.Errorf("pyString(x) = %q", got)
	}
}
