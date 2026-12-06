package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"ci-trainer/internal/fileio"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	ffmpegReleaseTag          = "v9.1"
	ffmpegReleaseBaseURL      = "https://github.com/binmgr/ffmpeg/releases/download/" + ffmpegReleaseTag + "/"
	maxFFmpegArchiveBytes     = int64(100 << 20)
	maxFFmpegExpandedBytes    = int64(160 << 20)
	ffmpegProgressInterval    = 150 * time.Millisecond
	ffmpegDependencyEventName = "ffmpeg:dependency_progress"
)

type ffmpegReleaseAsset struct {
	GOOS, GOARCH string
	Name, Format string
	Size         int64
	SHA256       string
}

var pinnedFFmpegAssets = []ffmpegReleaseAsset{
	{GOOS: "windows", GOARCH: "amd64", Name: "ffmpeg-windows-amd64.zip", Format: "zip", Size: 26266442, SHA256: "e00b01cdfeb44d8c23956200030e445a08fcf24788512f629be8a0ac08658625"},
	{GOOS: "darwin", GOARCH: "amd64", Name: "ffmpeg-darwin-amd64.tar.gz", Format: "tar.gz", Size: 23268191, SHA256: "4f5fadb134e379cd86a0b914f1101385454a6d715fe1fecc48b99bf28c3038b1"},
	{GOOS: "darwin", GOARCH: "arm64", Name: "ffmpeg-darwin-arm64.tar.gz", Format: "tar.gz", Size: 21301336, SHA256: "998769eea460fd501057f0fd6f70121b0e8b3a8af81645d5cc0d44b30af2d9a1"},
}

type ffmpegInstallJob struct {
	cancel   context.CancelFunc
	progress model.RuntimeDependencyProgress
}

// RuntimeDependencyService manages the app-local FFmpeg and FFprobe pair.
// The release tag, asset names, sizes and digests are deliberately pinned.
type RuntimeDependencyService struct {
	w       *Workspace
	client  *http.Client
	baseURL string

	mu     sync.Mutex
	job    *ffmpegInstallJob
	closed bool
	wg     sync.WaitGroup
}

func NewRuntimeDependencyService(w *Workspace) *RuntimeDependencyService {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 45 * time.Second
	transport.Proxy = asrDownloadProxy
	client := &http.Client{Transport: transport, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("FFmpeg 下载重定向次数过多")
		}
		host := strings.ToLower(request.URL.Hostname())
		if request.URL.Scheme != "https" || (host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
			return fmt.Errorf("拒绝不安全的 FFmpeg 下载重定向到 %s", request.URL.Host)
		}
		return nil
	}}
	return &RuntimeDependencyService{w: w, client: client, baseURL: ffmpegReleaseBaseURL}
}

func ffmpegAssetFor(goos, goarch string) (ffmpegReleaseAsset, bool) {
	for _, asset := range pinnedFFmpegAssets {
		if asset.GOOS == goos && asset.GOARCH == goarch {
			return asset, true
		}
	}
	return ffmpegReleaseAsset{}, false
}

func ffmpegPlatform(goos, goarch string) string {
	return goos + " / " + goarch
}

func ffmpegExecutableNames(goos string) (string, string) {
	if goos == "windows" {
		return "ffmpeg.exe", "ffprobe.exe"
	}
	return "ffmpeg", "ffprobe"
}

// GetFFmpegInfo checks both executables and reports whether they are managed,
// supplied by PATH, or need to be downloaded.
func (s *RuntimeDependencyService) GetFFmpegInfo() model.RuntimeDependencyInfo {
	info := model.RuntimeDependencyInfo{
		Platform: ffmpegPlatform(runtime.GOOS, runtime.GOARCH),
		Status:   "missing",
	}
	_, info.Supported = ffmpegAssetFor(runtime.GOOS, runtime.GOARCH)
	info.CanDownload = info.Supported

	s.mu.Lock()
	if s.job != nil {
		progress := s.job.progress
		info.Status, info.Progress = progress.Phase, &progress
		s.mu.Unlock()
		return info
	}
	if s.closed {
		info.Status, info.ErrorMsg = "error", "应用正在关闭，无法检查运行依赖"
		s.mu.Unlock()
		return info
	}
	s.mu.Unlock()

	ffmpegPath, ffmpegErr := media.Tool("ffmpeg")
	ffprobePath, ffprobeErr := media.Tool("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		if !info.Supported {
			info.Status = "unsupported"
			info.ErrorMsg = "此系统暂不支持自动下载，请手动安装 FFmpeg 并将 ffmpeg、ffprobe 加入 PATH。"
		}
		return info
	}
	info.FFmpegPath, info.FFprobePath = ffmpegPath, ffprobePath
	info.Source = ffmpegSource(ffmpegPath, ffprobePath, s.w.root)
	ctx, cancel := context.WithTimeout(s.w.ctx, 15*time.Second)
	defer cancel()
	ffmpegVersion, err := verifyRuntimeBinary(ctx, ffmpegPath, "ffmpeg")
	if err != nil {
		info.Status = "error"
		info.ErrorMsg = fmt.Sprintf("找到 FFmpeg，但无法启动：%v", err)
		return info
	}
	ffprobeVersion, err := verifyRuntimeBinary(ctx, ffprobePath, "ffprobe")
	if err != nil {
		info.Status = "error"
		info.ErrorMsg = fmt.Sprintf("找到 FFprobe，但无法启动：%v", err)
		return info
	}
	info.Status = "ready"
	info.Version = ffmpegVersion
	if ffprobeVersion != ffmpegVersion {
		info.Version = ffmpegVersion + " / ffprobe " + ffprobeVersion
	}
	return info
}

func ffmpegSource(ffmpegPath, ffprobePath, dataDir string) string {
	managed := filepath.Join(dataDir, "bin")
	ffmpegManaged := sameLocalPath(filepath.Dir(ffmpegPath), managed)
	ffprobeManaged := sameLocalPath(filepath.Dir(ffprobePath), managed)
	switch {
	case ffmpegManaged && ffprobeManaged:
		return "managed"
	case ffmpegManaged || ffprobeManaged:
		return "mixed"
	default:
		return "PATH"
	}
}

func sameLocalPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func verifyRuntimeBinary(ctx context.Context, binary, expected string) (string, error) {
	cmd := media.Command(ctx, binary, "-version")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		message := strings.TrimSpace(stderr.String())
		if len(message) > 400 {
			message = message[len(message)-400:]
		}
		return "", fmt.Errorf("%s: %w %s", expected, err, strings.ToValidUTF8(message, "�"))
	}
	return parseRuntimeVersion(expected, string(output))
}

func parseRuntimeVersion(expected, output string) (string, error) {
	line := strings.TrimSpace(strings.SplitN(output, "\n", 2)[0])
	prefix := expected + " version "
	if !strings.HasPrefix(line, prefix) {
		return "", fmt.Errorf("版本输出无效：%s", line)
	}
	versionParts := strings.Fields(strings.TrimPrefix(line, prefix))
	if len(versionParts) == 0 {
		return "", errors.New("版本输出缺少版本号")
	}
	return versionParts[0], nil
}

// DownloadFFmpeg downloads, verifies, extracts and validates the pinned
// platform pair, then swaps the complete app-local bin directory into place.
func (s *RuntimeDependencyService) DownloadFFmpeg() error {
	asset, supported := ffmpegAssetFor(runtime.GOOS, runtime.GOARCH)
	if !supported {
		return fmt.Errorf("%s 暂不支持自动下载 FFmpeg", ffmpegPlatform(runtime.GOOS, runtime.GOARCH))
	}
	if s.w.ctx.Err() != nil {
		return context.Canceled
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	if s.job != nil {
		s.mu.Unlock()
		return errors.New("FFmpeg 依赖下载已在进行中")
	}
	ctx, cancel := context.WithCancel(s.w.ctx)
	job := &ffmpegInstallJob{cancel: cancel, progress: model.RuntimeDependencyProgress{Phase: "downloading", TotalBytes: asset.Size}}
	s.job = job
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	defer cancel()

	s.publishProgress(job, job.progress)
	err := s.installFFmpeg(ctx, asset, job)
	canceled := errors.Is(ctx.Err(), context.Canceled)
	s.mu.Lock()
	if s.job == job {
		s.job = nil
	}
	progress := job.progress
	s.mu.Unlock()
	if canceled {
		progress.Phase = "canceled"
		progress.ErrorMsg = ""
		s.publishProgress(job, progress)
		return nil
	}
	if err != nil {
		progress.Phase, progress.ErrorMsg = "error", err.Error()
		s.publishProgress(job, progress)
		return err
	}
	progress.Phase, progress.Percent, progress.BytesPerSecond = "ready", 100, 0
	s.publishProgress(job, progress)
	return nil
}

func (s *RuntimeDependencyService) CancelFFmpegDownload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		s.job.cancel()
	}
	return nil
}

func (s *RuntimeDependencyService) close() {
	s.mu.Lock()
	s.closed = true
	if s.job != nil {
		s.job.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.client.CloseIdleConnections()
}

func (s *RuntimeDependencyService) publishProgress(job *ffmpegInstallJob, progress model.RuntimeDependencyProgress) {
	s.mu.Lock()
	if s.job == job {
		job.progress = progress
	}
	s.mu.Unlock()
	s.w.emit(ffmpegDependencyEventName, progress)
}

func (s *RuntimeDependencyService) installFFmpeg(ctx context.Context, asset ffmpegReleaseAsset, job *ffmpegInstallJob) (result error) {
	if asset.Size <= 0 || asset.Size > maxFFmpegArchiveBytes {
		return errors.New("FFmpeg 发布包大小无效")
	}
	checksum, err := hex.DecodeString(asset.SHA256)
	if err != nil || len(checksum) != sha256.Size {
		return errors.New("FFmpeg 下载缺少有效的 SHA-256 校验值")
	}
	if err := os.MkdirAll(s.w.root, 0700); err != nil {
		return fmt.Errorf("创建软件数据目录: %w", err)
	}
	data, err := os.OpenRoot(s.w.root)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, data.Close()) }()
	staging := ".ffmpeg-install-" + uuid.NewString()
	if err := data.Mkdir(staging, 0700); err != nil {
		return err
	}
	defer func() {
		if err := data.RemoveAll(staging); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.w.report(fmt.Errorf("清理 FFmpeg 临时目录: %w", err))
		}
	}()
	stage, err := data.OpenRoot(staging)
	if err != nil {
		return err
	}
	archive, err := stage.OpenFile("archive.tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		stage.Close()
		return err
	}
	update := func(progress model.RuntimeDependencyProgress) { s.publishProgress(job, progress) }
	if err = s.downloadArchive(ctx, asset, archive, update); err == nil {
		err = archive.Sync()
	}
	if err = errors.Join(err, archive.Close()); err != nil {
		stage.Close()
		return err
	}
	update(model.RuntimeDependencyProgress{Phase: "extracting", DownloadedBytes: asset.Size, TotalBytes: asset.Size, Percent: 100})
	archive, err = stage.Open("archive.tmp")
	if err != nil {
		stage.Close()
		return err
	}
	if err = extractFFmpegExecutables(ctx, archive, stage, asset.Format, runtime.GOOS); err == nil {
		err = ctx.Err()
	}
	if err = errors.Join(err, archive.Close()); err != nil {
		stage.Close()
		return err
	}
	if err := stage.Remove("archive.tmp"); err != nil {
		stage.Close()
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		for _, name := range []string{"ffmpeg", "ffprobe"} {
			binary := filepath.Join(s.w.root, staging, name)
			if err := os.Chmod(binary, 0755); err != nil {
				return fmt.Errorf("设置 %s 可执行权限: %w", name, err)
			}
		}
		removeMacQuarantine(ctx, filepath.Join(s.w.root, staging), runtime.GOOS)
	}
	if err := verifyFFmpegDirectory(ctx, filepath.Join(s.w.root, staging), runtime.GOOS); err != nil {
		return fmt.Errorf("下载的 FFmpeg 无法运行：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return promoteFFmpegDirectory(data, staging)
}

func removeMacQuarantine(ctx context.Context, directory, goos string) {
	if goos != "darwin" {
		return
	}
	ffmpegName, ffprobeName := ffmpegExecutableNames(goos)
	for _, name := range []string{ffmpegName, ffprobeName} {
		cmd := media.Command(ctx, "/usr/bin/xattr", "-d", "com.apple.quarantine", filepath.Join(directory, name))
		_ = cmd.Run() // Downloads made by Go usually have no quarantine attribute.
	}
}

func (s *RuntimeDependencyService) downloadArchive(ctx context.Context, asset ffmpegReleaseAsset, destination *os.File, update func(model.RuntimeDependencyProgress)) error {
	return downloadFFmpegArchive(ctx, s.client, s.baseURL+asset.Name, asset, destination, update)
}

func downloadFFmpegArchive(ctx context.Context, client *http.Client, address string, asset ffmpegReleaseAsset, destination *os.File, update func(model.RuntimeDependencyProgress)) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", "CI-EXP-plus-runtime-dependency")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("FFmpeg 下载源返回 HTTP %d", response.StatusCode)
	}
	if response.ContentLength > maxFFmpegArchiveBytes || (response.ContentLength >= 0 && response.ContentLength != asset.Size) {
		return errors.New("FFmpeg 发布包大小与固定清单不符")
	}
	digest := sha256.New()
	lastUpdate, lastBytes := time.Now(), int64(0)
	progress := model.RuntimeDependencyProgress{Phase: "downloading", TotalBytes: asset.Size}
	reader := fileio.Reader{Context: ctx, Source: io.LimitReader(response.Body, asset.Size+1), OnRead: func(n int) {
		progress.DownloadedBytes += int64(n)
		now := time.Now()
		if now.Sub(lastUpdate) < ffmpegProgressInterval {
			return
		}
		progress.Percent = min(100, float64(progress.DownloadedBytes)*100/float64(asset.Size))
		progress.BytesPerSecond = float64(progress.DownloadedBytes-lastBytes) / now.Sub(lastUpdate).Seconds()
		lastUpdate, lastBytes = now, progress.DownloadedBytes
		update(progress)
	}}
	count, err := io.Copy(io.MultiWriter(destination, digest), reader)
	if err != nil {
		return err
	}
	if count != asset.Size || count > maxFFmpegArchiveBytes {
		return fmt.Errorf("FFmpeg 发布包字节数不符：需要 %d，收到 %d", asset.Size, count)
	}
	if !bytes.Equal(digest.Sum(nil), mustDecodeSHA256(asset.SHA256)) {
		return errors.New("FFmpeg 发布包 SHA-256 校验失败，未安装文件")
	}
	progress.DownloadedBytes, progress.Percent, progress.BytesPerSecond = count, 100, 0
	update(progress)
	return nil
}

func mustDecodeSHA256(value string) []byte {
	digest, _ := hex.DecodeString(value)
	return digest
}

func extractFFmpegExecutables(ctx context.Context, archive *os.File, destination *os.Root, format, goos string) error {
	ffmpegName, ffprobeName := ffmpegExecutableNames(goos)
	wanted := map[string]bool{ffmpegName: false, ffprobeName: false}
	switch format {
	case "zip":
		info, err := archive.Stat()
		if err != nil {
			return err
		}
		reader, err := zip.NewReader(archive, info.Size())
		if err != nil {
			return err
		}
		var expanded int64
		for _, entry := range reader.File {
			if err := ctx.Err(); err != nil {
				return err
			}
			name, err := ffmpegArchiveName(entry.Name, entry.FileInfo().IsDir())
			if err != nil {
				return err
			}
			if entry.FileInfo().IsDir() {
				continue
			}
			if !entry.Mode().IsRegular() {
				return fmt.Errorf("压缩包中的 %q 不是普通文件", entry.Name)
			}
			if entry.UncompressedSize64 > uint64(maxFFmpegExpandedBytes-expanded) {
				return errors.New("FFmpeg 压缩包展开体积超出限制")
			}
			expanded += int64(entry.UncompressedSize64)
			if _, ok := wanted[name]; !ok {
				continue
			}
			if wanted[name] {
				return fmt.Errorf("FFmpeg 压缩包包含重复文件 %q", name)
			}
			input, err := entry.Open()
			if err != nil {
				return err
			}
			err = copyFFmpegExecutable(ctx, destination, name, input, int64(entry.UncompressedSize64))
			if err = errors.Join(err, input.Close()); err != nil {
				return err
			}
			wanted[name] = true
		}
	case "tar.gz":
		gzipReader, err := gzip.NewReader(fileio.Reader{Context: ctx, Source: archive})
		if err != nil {
			return err
		}
		reader := tar.NewReader(fileio.Reader{Context: ctx, Source: gzipReader})
		var expanded int64
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, gzipReader.Close())
			}
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return errors.Join(err, gzipReader.Close())
			}
			isDir := header.Typeflag == tar.TypeDir
			name, err := ffmpegArchiveName(header.Name, isDir)
			if err != nil {
				return errors.Join(err, gzipReader.Close())
			}
			if isDir {
				continue
			}
			if header.Typeflag != tar.TypeReg && header.Typeflag != 0 {
				return errors.Join(fmt.Errorf("压缩包中的 %q 不是普通文件", header.Name), gzipReader.Close())
			}
			if header.Size < 0 || header.Size > maxFFmpegExpandedBytes-expanded {
				return errors.Join(errors.New("FFmpeg 压缩包展开体积超出限制"), gzipReader.Close())
			}
			expanded += header.Size
			if _, ok := wanted[name]; !ok {
				continue
			}
			if wanted[name] {
				return errors.Join(fmt.Errorf("FFmpeg 压缩包包含重复文件 %q", name), gzipReader.Close())
			}
			if err := copyFFmpegExecutable(ctx, destination, name, reader, header.Size); err != nil {
				return errors.Join(err, gzipReader.Close())
			}
			wanted[name] = true
		}
		if err := gzipReader.Close(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的 FFmpeg 压缩格式 %q", format)
	}
	for name, found := range wanted {
		if !found {
			return fmt.Errorf("FFmpeg 压缩包缺少 %s", name)
		}
	}
	return nil
}

func ffmpegArchiveName(raw string, directory bool) (string, error) {
	if strings.ContainsAny(raw, "\\:\x00") {
		return "", fmt.Errorf("压缩包路径无效: %q", raw)
	}
	name := strings.TrimPrefix(raw, "./")
	if directory {
		name = strings.TrimSuffix(name, "/")
	}
	if !fs.ValidPath(name) || strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("压缩包路径无效: %q", raw)
	}
	return path.Base(name), nil
}

func copyFFmpegExecutable(ctx context.Context, destination *os.Root, name string, input io.Reader, size int64) error {
	if size < 0 || size > maxFFmpegExpandedBytes {
		return errors.New("FFmpeg 二进制文件大小超出限制")
	}
	output, err := destination.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	reader := fileio.Reader{Context: ctx, Source: io.LimitReader(input, size+1)}
	count, err := io.Copy(output, reader)
	if err == nil && count != size {
		err = fmt.Errorf("%s 解压大小不符：需要 %d，收到 %d", name, size, count)
	}
	if err == nil {
		err = output.Sync()
	}
	return errors.Join(err, output.Close())
}

func verifyFFmpegDirectory(ctx context.Context, directory, goos string) error {
	ffmpegName, ffprobeName := ffmpegExecutableNames(goos)
	if _, err := verifyRuntimeBinary(ctx, filepath.Join(directory, ffmpegName), "ffmpeg"); err != nil {
		return err
	}
	if _, err := verifyRuntimeBinary(ctx, filepath.Join(directory, ffprobeName), "ffprobe"); err != nil {
		return err
	}
	return nil
}

func promoteFFmpegDirectory(data *os.Root, staging string) error {
	if info, err := data.Lstat("bin"); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("软件 bin 目录不是安全的普通目录")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	backup := ".ffmpeg-backup-" + uuid.NewString()
	info, err := data.Lstat("bin")
	hasBackup := err == nil && info.IsDir()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if hasBackup {
		if err := data.Rename("bin", backup); err != nil {
			return fmt.Errorf("暂存旧 FFmpeg: %w", err)
		}
	}
	if err := data.Rename(staging, "bin"); err != nil {
		if hasBackup {
			return errors.Join(fmt.Errorf("安装 FFmpeg: %w", err), data.Rename(backup, "bin"))
		}
		return fmt.Errorf("安装 FFmpeg: %w", err)
	}
	if hasBackup {
		if err := data.RemoveAll(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("FFmpeg 已安装，但清理旧版本失败：%w", err)
		}
	}
	return nil
}
