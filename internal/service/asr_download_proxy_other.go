//go:build !windows

package service

import (
	"net/http"
	"net/url"
)

func asrDownloadProxy(request *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(request)
}
