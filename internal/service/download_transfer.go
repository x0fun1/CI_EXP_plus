package service

import (
	"bytes"
	"ci-trainer/internal/fileio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type verifiedDownloadSpec struct {
	URL          string
	UserAgent    string
	ExpectedSize int64
	MaxBytes     int64
	SHA256Hex    string
	OnRead       func(int)
	Label        string
}

func downloadVerifiedFile(ctx context.Context, client *http.Client, spec verifiedDownloadSpec, destination *os.File) (int64, error) {
	checksum, err := hex.DecodeString(spec.SHA256Hex)
	if err != nil || len(checksum) != sha256.Size {
		return 0, fmt.Errorf("%s缺少有效的 SHA-256 校验值", spec.Label)
	}
	if spec.ExpectedSize < 0 || spec.ExpectedSize > spec.MaxBytes {
		return 0, fmt.Errorf("%s大小无效", spec.Label)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	if spec.UserAgent != "" {
		request.Header.Set("User-Agent", spec.UserAgent)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%s下载源返回 HTTP %d", spec.Label, response.StatusCode)
	}
	if response.ContentLength > spec.MaxBytes || (spec.ExpectedSize > 0 && response.ContentLength >= 0 && response.ContentLength != spec.ExpectedSize) {
		return 0, fmt.Errorf("%s下载源报告的文件大小与固定清单不符", spec.Label)
	}
	limit := spec.MaxBytes
	if spec.ExpectedSize > 0 {
		limit = spec.ExpectedSize
	}
	digest := sha256.New()
	reader := fileio.Reader{Context: ctx, Source: io.LimitReader(response.Body, limit+1), OnRead: spec.OnRead}
	count, err := io.Copy(io.MultiWriter(destination, digest), reader)
	if err != nil {
		return count, err
	}
	if count == 0 || count > limit || (spec.ExpectedSize > 0 && count != spec.ExpectedSize) {
		return count, fmt.Errorf("%s实际字节数不符：需要 %d，收到 %d", spec.Label, spec.ExpectedSize, count)
	}
	if !bytes.Equal(digest.Sum(nil), checksum) {
		return count, fmt.Errorf("%s SHA-256 完整性校验失败", spec.Label)
	}
	return count, nil
}

func writeExtractedFile(ctx context.Context, root *os.Root, name string, input io.Reader, size, maxBytes int64, mode os.FileMode) error {
	if size < 0 || size > maxBytes {
		return errors.New("解压文件大小超出限制")
	}
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	output, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	reader := fileio.Reader{Context: ctx, Source: io.LimitReader(input, size+1)}
	n, err := io.Copy(output, reader)
	if err == nil && n != size {
		err = fmt.Errorf("%s 解压大小不符：需要 %d，收到 %d", name, size, n)
	}
	if err == nil {
		err = output.Sync()
	}
	return errors.Join(err, output.Close())
}

func validateArchiveRelPath(name string) (string, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
		return "", fmt.Errorf("压缩包路径无效: %q", name)
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimRight(part, " .") != part {
			return "", fmt.Errorf("压缩包路径无效: %q", name)
		}
	}
	local := filepath.FromSlash(name)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("压缩包路径无效: %q", name)
	}
	return local, nil
}

func normalizeArchiveEntry(raw string, directory bool) (string, error) {
	name := strings.TrimPrefix(raw, "./")
	if directory {
		name = strings.TrimSuffix(name, "/")
		if name == "." || name == "" {
			if raw == "." || raw == "./" {
				return "", nil
			}
			return "", fmt.Errorf("压缩包路径无效: %q", raw)
		}
	}
	if _, err := validateArchiveRelPath(name); err != nil {
		return "", err
	}
	return name, nil
}
