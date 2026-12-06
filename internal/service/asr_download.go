package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/model"
)

const (
	maxASRArtifactBytes = 16 << 30
	asrProgressInterval = 150 * time.Millisecond
)

type asrDownloadMeter struct {
	progress model.ASRDownloadProgress
	update   func(model.ASRDownloadProgress)
	last     time.Time
	lastSize int64
}

func (m *asrDownloadMeter) publish(phase string) {
	m.progress.Phase = phase
	m.progress.BytesPerSecond = 0
	m.last = time.Now()
	m.lastSize = m.progress.DownloadedBytes
	m.measurePercent()
	m.update(m.progress)
}

func (m *asrDownloadMeter) count(n int) {
	m.progress.DownloadedBytes += int64(n)
	now := time.Now()
	elapsed := now.Sub(m.last)
	if elapsed < asrProgressInterval {
		return
	}
	m.progress.BytesPerSecond = float64(m.progress.DownloadedBytes-m.lastSize) / elapsed.Seconds()
	m.last, m.lastSize = now, m.progress.DownloadedBytes
	m.measurePercent()
	m.update(m.progress)
}

func (m *asrDownloadMeter) measurePercent() {
	if m.progress.TotalBytes > 0 {
		m.progress.Percent = min(100, float64(m.progress.DownloadedBytes)*100/float64(m.progress.TotalBytes))
	}
}

type asrContextReader struct {
	ctx   context.Context
	r     io.Reader
	count func(int)
}

func (r asrContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if r.count != nil && n != 0 {
		r.count(n)
	}
	return n, err
}

func (m *ASRModelManager) downloadPackage(ctx context.Context, pkg asrPackage, mirror bool, files *os.Root, update func(model.ASRDownloadProgress)) error {
	if len(pkg.Files) == 0 {
		return errors.New("此模型没有可下载文件")
	}
	var total int64
	for _, file := range pkg.Files {
		if file.Size <= 0 || file.Size > maxASRArtifactBytes {
			total = 0
			break
		}
		total += file.Size
	}
	meter := asrDownloadMeter{progress: model.ASRDownloadProgress{ModelID: pkg.ID, TotalBytes: total}, update: update}
	for index, file := range pkg.Files {
		meter.publish("downloading")
		temporary := fmt.Sprintf(".asr-artifact-%d.tmp", index)
		if err := m.downloadASRArtifact(ctx, file, mirror, files, temporary, &meter); err != nil {
			return fmt.Errorf("下载 %s: %w", file.Name, err)
		}
		meter.publish("extracting")
		if err := installASRArtifact(ctx, files, temporary, file); err != nil {
			return fmt.Errorf("安装 %s: %w", file.Name, err)
		}
	}
	return nil
}

func (m *ASRModelManager) downloadASRArtifact(ctx context.Context, file asrDownloadFile, mirror bool, files *os.Root, temporary string, meter *asrDownloadMeter) error {
	checksum, err := hex.DecodeString(file.SHA256)
	if err != nil || len(checksum) != sha256.Size {
		return errors.New("模型下载缺少有效的 SHA-256 校验值")
	}
	if file.Size < 0 || file.Size > maxASRArtifactBytes {
		return errors.New("模型下载大小无效")
	}
	address := file.DefaultURL
	if mirror && file.MirrorURL != "" {
		address = file.MirrorURL
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept-Encoding", "identity")
	response, err := m.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("下载源返回 HTTP %d", response.StatusCode)
	}
	if response.ContentLength > maxASRArtifactBytes || (file.Size > 0 && response.ContentLength >= 0 && response.ContentLength != file.Size) {
		return errors.New("下载源报告的文件大小与模型清单不符")
	}
	f, err := files.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	var limit int64 = maxASRArtifactBytes
	if file.Size > 0 {
		limit = file.Size
	}
	digest := sha256.New()
	reader := asrContextReader{ctx: ctx, r: io.LimitReader(response.Body, limit+1), count: meter.count}
	count, err := io.Copy(io.MultiWriter(f, digest), reader)
	if err == nil {
		switch {
		case count == 0 || count > limit || (file.Size > 0 && count != file.Size):
			err = errors.New("实际文件大小与模型清单不符")
		case !bytes.Equal(digest.Sum(nil), checksum):
			err = errors.New("模型文件完整性校验失败，请重试或切换下载源")
		default:
			err = f.Sync()
		}
	}
	return errors.Join(err, f.Close())
}

func installASRArtifact(ctx context.Context, files *os.Root, temporary string, file asrDownloadFile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if file.Prefix != "" {
		if _, err := asrLocalPath(file.Prefix); err != nil {
			return err
		}
	}
	if file.Archive == "" {
		name, err := asrLocalPath(file.Name)
		if err != nil {
			return err
		}
		if file.Prefix != "" {
			name = filepath.Join(filepath.FromSlash(file.Prefix), name)
		}
		if err := files.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if _, err := files.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("模型清单有重复文件: %s", name)
		}
		return files.Rename(temporary, name)
	}
	for _, name := range file.Contents {
		if _, err := asrLocalPath(name); err != nil {
			return err
		}
	}
	archive, err := files.Open(temporary)
	if err != nil {
		return err
	}
	switch file.Archive {
	case "tar.bz2":
		in := bzip2.NewReader(asrContextReader{ctx: ctx, r: archive})
		err = extractASRTar(ctx, files, in, file)
	case "tar.gz":
		var in *gzip.Reader
		in, err = gzip.NewReader(asrContextReader{ctx: ctx, r: archive})
		if err == nil {
			err = errors.Join(extractASRTar(ctx, files, in, file), in.Close())
		}
	case "zip":
		err = extractASRZip(ctx, files, archive, file)
	default:
		err = errors.New("不支持此模型压缩格式")
	}
	if err := errors.Join(err, archive.Close()); err != nil {
		return err
	}
	return files.Remove(temporary)
}

func asrLocalPath(name string) (string, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
		return "", fmt.Errorf("不安全的模型文件路径: %q", name)
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimRight(part, " .") != part {
			return "", fmt.Errorf("不安全的模型文件路径: %q", name)
		}
	}
	local := filepath.FromSlash(name)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("不安全的模型文件路径: %q", name)
	}
	return local, nil
}

func asrArchiveTarget(raw string, directory bool, file asrDownloadFile) (string, error) {
	name := strings.TrimPrefix(raw, "./")
	if directory {
		name = strings.TrimSuffix(name, "/")
		if name == "." || name == "" {
			if raw == "." || raw == "./" {
				return "", nil
			}
			return "", fmt.Errorf("不安全的模型压缩路径: %q", raw)
		}
	}
	if _, err := asrLocalPath(name); err != nil {
		return "", err
	}
	if directory {
		return "", nil
	}
	if len(file.Contents) == 0 {
		return asrLocalPath(path.Join(file.Prefix, name))
	}
	_, belowRoot, _ := strings.Cut(name, "/")
	for _, allowed := range file.Contents {
		if name == allowed || belowRoot == allowed || (!strings.Contains(allowed, "/") && path.Base(name) == allowed) {
			return asrLocalPath(path.Join(file.Prefix, allowed))
		}
		if strings.ContainsAny(allowed, "*?[") {
			candidates := []string{name, belowRoot}
			if !strings.Contains(allowed, "/") {
				candidates = []string{path.Base(name)}
			}
			for _, candidate := range candidates {
				if matched, err := path.Match(allowed, candidate); err != nil {
					return "", err
				} else if matched && candidate != "" {
					return asrLocalPath(path.Join(file.Prefix, candidate))
				}
			}
		}
	}
	return "", nil
}

func extractASRTar(ctx context.Context, files *os.Root, archive io.Reader, file asrDownloadFile) error {
	reader := tar.NewReader(archive)
	var extracted int64
	aliases := make(map[string]string)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := reader.Next()
		if err == io.EOF {
			return linkASRRuntimeAliases(ctx, files, aliases)
		}
		if err != nil {
			return err
		}
		if header.Size < 0 || header.Size > maxASRArtifactBytes-extracted {
			return errors.New("模型解压后的大小超出限制")
		}
		extracted += header.Size
		name, err := asrArchiveTarget(header.Name, header.Typeflag == tar.TypeDir, file)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if _, claimed := aliases[name]; claimed {
			return fmt.Errorf("模型清单有重复文件: %s", name)
		}
		if header.Typeflag == tar.TypeSymlink {
			target, err := asrLocalPath(header.Linkname)
			if err != nil || filepath.Base(target) != target {
				return fmt.Errorf("运行库别名 %q 指向不安全的路径", header.Name)
			}
			aliases[name] = filepath.Join(filepath.Dir(name), target)
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return fmt.Errorf("模型压缩包中的 %q 不是普通文件", header.Name)
		}
		if err := copyASRFile(ctx, files, name, reader, header.Size, header.FileInfo().Mode()); err != nil {
			return err
		}
	}
}

// A verified runtime may use chains of versioned library names. Materialize
// those aliases as hardlinks inside the staging directory so no symbolic
// links from the archive survive installation.
func linkASRRuntimeAliases(ctx context.Context, files *os.Root, aliases map[string]string) error {
	for name, source := range aliases {
		if err := ctx.Err(); err != nil {
			return err
		}
		for steps := 0; ; steps++ {
			if steps >= len(aliases) {
				return fmt.Errorf("运行库别名 %q 存在循环", name)
			}
			next, linked := aliases[source]
			if !linked {
				break
			}
			source = next
		}
		info, err := files.Lstat(source)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("运行库别名 %q 缺少普通目标文件 %q", name, source)
		}
		if err := files.Link(source, name); err != nil {
			return fmt.Errorf("保存运行库别名 %q: %w", name, err)
		}
	}
	return nil
}

func extractASRZip(ctx context.Context, files *os.Root, archive *os.File, file asrDownloadFile) error {
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	reader, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return err
	}
	var extracted int64
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, err := asrArchiveTarget(entry.Name, entry.FileInfo().IsDir(), file)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if !entry.Mode().IsRegular() {
			return fmt.Errorf("模型压缩包中的 %q 不是普通文件", entry.Name)
		}
		if entry.UncompressedSize64 > uint64(maxASRArtifactBytes-extracted) {
			return errors.New("模型解压后的大小超出限制")
		}
		size := int64(entry.UncompressedSize64)
		extracted += size
		input, err := entry.Open()
		if err != nil {
			return err
		}
		err = copyASRFile(ctx, files, name, input, size, entry.Mode())
		if err := errors.Join(err, input.Close()); err != nil {
			return err
		}
	}
	return nil
}

func copyASRFile(ctx context.Context, root *os.Root, name string, input io.Reader, size int64, sourceMode os.FileMode) error {
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if sourceMode&0100 != 0 {
		mode = 0700
	}
	output, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	reader := asrContextReader{ctx: ctx, r: io.LimitReader(input, size+1)}
	n, err := io.Copy(output, reader)
	if err == nil && n != size {
		err = fmt.Errorf("模型文件 %s 解压大小与清单不符", name)
	}
	if err == nil {
		err = output.Sync()
	}
	return errors.Join(err, output.Close())
}
