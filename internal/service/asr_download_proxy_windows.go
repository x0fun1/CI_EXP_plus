//go:build windows

package service

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/sys/windows/registry"
)

func asrDownloadProxy(request *http.Request) (*url.URL, error) {
	config := httpproxy.FromEnvironment()
	if (request.URL.Scheme == "https" && config.HTTPSProxy != "") || (request.URL.Scheme == "http" && config.HTTPProxy != "") {
		return config.ProxyFunc()(request.URL)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer key.Close()
	if enabled, _, err := key.GetIntegerValue("ProxyEnable"); err != nil || enabled == 0 {
		return nil, nil
	}
	if bypass, _, err := key.GetStringValue("ProxyOverride"); err == nil && bypassSystemProxy(request.URL, bypass) {
		return nil, nil
	}
	proxy, _, err := key.GetStringValue("ProxyServer")
	if err != nil {
		return nil, nil
	}
	proxy = systemProxyForScheme(proxy, request.URL.Scheme)
	if request.URL.Scheme == "https" {
		config.HTTPSProxy = proxy
	} else {
		config.HTTPProxy = proxy
	}
	return config.ProxyFunc()(request.URL)
}

func bypassSystemProxy(address *url.URL, settings string) bool {
	host := strings.ToLower(address.Hostname())
	for _, rule := range strings.Split(settings, ";") {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "<local>" && !strings.ContainsAny(host, ".:") {
			return true
		}
		if matched, _ := path.Match(rule, host); matched {
			return true
		}
		if matched, _ := path.Match(rule, strings.ToLower(address.Host)); matched {
			return true
		}
	}
	return false
}

func systemProxyForScheme(settings, scheme string) string {
	for _, entry := range strings.Split(settings, ";") {
		prefix, address, scoped := strings.Cut(entry, "=")
		if !scoped {
			return strings.TrimSpace(entry)
		}
		if strings.EqualFold(strings.TrimSpace(prefix), scheme) {
			return strings.TrimSpace(address)
		}
	}
	return ""
}
