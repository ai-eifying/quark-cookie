package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 内嵌 Mozilla CA 根证书。Android/Termux 上通常没有 Go 默认查找的系统证书
// 路径，内嵌一份可以保证 HTTPS 校验开箱可用（仍会同时加载系统与
// SSL_CERT_FILE 指定的证书）。
//
//go:embed assets/cacert.pem
var embeddedCA []byte

var (
	rootsOnce sync.Once
	rootsPool *x509.CertPool
)

func rootCertPool() *x509.CertPool {
	rootsOnce.Do(func() {
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		pool.AppendCertsFromPEM(embeddedCA)
		if file := os.Getenv("SSL_CERT_FILE"); file != "" {
			if data, err := os.ReadFile(file); err == nil {
				pool.AppendCertsFromPEM(data)
			}
		}
		rootsPool = pool
	})
	return rootsPool
}

// newHTTPClient 创建一个支持 Cookie Jar、代理环境变量与内嵌根证书的客户端。
func newHTTPClient(jar http.CookieJar) *http.Client {
	baseDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           resilientDialContext(baseDialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{RootCAs: rootCertPool()},
	}
	return &http.Client{Transport: transport, Jar: jar}
}

// resilientDialContext 先使用系统解析，失败后回退到 Termux/Android 的 DNS。
// 纯 Go 静态二进制在 Termux 中运行时，/etc/resolv.conf 可能不存在，
// 因此这里额外读取 $PREFIX/etc/resolv.conf、getprop net.dns* 以及公共 DNS。
func resilientDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return base.DialContext(ctx, network, addr)
		}
		if ip := net.ParseIP(host); ip != nil {
			return base.DialContext(ctx, network, addr)
		}

		ips := resolveHost(ctx, host)
		if len(ips) == 0 {
			return nil, &net.OpError{
				Op:  "dial",
				Net: network,
				Err: fmt.Errorf("无法解析主机 %s", host),
			}
		}

		var lastErr error
		for _, ip := range ips {
			conn, err := base.DialContext(ctx, network, net.JoinHostPort(ip, port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("无法连接 %s", host)
		}
		return nil, lastErr
	}
}

type cachedIPs struct {
	ips     []string
	expires time.Time
}

var dnsCache = struct {
	sync.Mutex
	entries map[string]cachedIPs
}{entries: map[string]cachedIPs{}}

// resolveHost 返回主机的 IP 列表，优先 IPv4。成功结果缓存 5 分钟。
func resolveHost(ctx context.Context, host string) []string {
	if host == "" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		return []string{host}
	}

	now := time.Now()
	dnsCache.Lock()
	if entry, ok := dnsCache.entries[host]; ok && now.Before(entry.expires) {
		ips := entry.ips
		dnsCache.Unlock()
		return ips
	}
	dnsCache.Unlock()

	ips := lookupWithSystemResolver(ctx, host)
	if len(ips) == 0 {
		for _, server := range fallbackDNSServers() {
			if ctx.Err() != nil {
				break
			}
			if found := lookupWithServer(ctx, host, server); len(found) > 0 {
				ips = found
				break
			}
		}
	}

	if len(ips) > 0 {
		dnsCache.Lock()
		dnsCache.entries[host] = cachedIPs{ips: ips, expires: time.Now().Add(5 * time.Minute)}
		dnsCache.Unlock()
	}
	return ips
}

func lookupWithSystemResolver(ctx context.Context, host string) []string {
	lookupCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return nil
	}
	return orderIPs(addrs)
}

func lookupWithServer(ctx context.Context, host, server string) []string {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if strings.HasPrefix(network, "tcp") {
				return dialer.DialContext(ctx, "tcp", server)
			}
			return dialer.DialContext(ctx, "udp", server)
		},
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	addrs, err := resolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return nil
	}
	return orderIPs(addrs)
}

func orderIPs(addrs []net.IPAddr) []string {
	var v4, v6 []string
	for _, addr := range addrs {
		if addr.IP == nil {
			continue
		}
		if ip4 := addr.IP.To4(); ip4 != nil {
			v4 = append(v4, ip4.String())
		} else {
			v6 = append(v6, addr.IP.String())
		}
	}
	v4 = uniqueStrings(v4)
	return append(v4, uniqueStrings(v6)...)
}

func uniqueStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := items[:0]
	for _, item := range items {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// fallbackDNSServers 汇总可用的 DNS 服务器地址（host:port）。
func fallbackDNSServers() []string {
	var servers []string
	seen := map[string]bool{}

	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			host, port = strings.Trim(addr, "[]"), "53"
		}
		if net.ParseIP(host) == nil {
			return
		}
		if port == "" {
			port = "53"
		}
		full := net.JoinHostPort(host, port)
		if seen[full] {
			return
		}
		seen[full] = true
		servers = append(servers, full)
	}

	addResolvConf := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.EqualFold(fields[0], "nameserver") {
				add(fields[1])
			}
		}
	}

	// Termux 的 $PREFIX/etc/resolv.conf。
	if prefix := os.Getenv("PREFIX"); prefix != "" {
		addResolvConf(filepath.Join(prefix, "etc", "resolv.conf"))
	}
	addResolvConf("/etc/resolv.conf")

	// Android 系统属性（Termux 中 getprop 通常可用）。
	for _, prop := range []string{"net.dns1", "net.dns2", "net.dns3", "net.dns4"} {
		propCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		out, err := exec.CommandContext(propCtx, "getprop", prop).Output()
		cancel()
		if err == nil {
			add(string(out))
		}
	}

	// 最后回退到公共 DNS。
	for _, addr := range []string{"223.5.5.5", "119.29.29.29", "8.8.8.8", "1.1.1.1"} {
		add(addr)
	}
	return servers
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			if len(path) == 1 {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
