package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

const asrSelectionFile = "asr-models.json"

var errNoActiveASRModel = errors.New("尚未启用本地语音识别模型")

type asrPackage struct {
	ID, Name, Description string
	Files                 []asrDownloadFile
	MirrorFiles           []asrDownloadFile
	Required              []string
	Unsupported           string
}

type asrDownloadFile struct {
	Name, DefaultURL, MirrorURL, SHA256 string
	Size                                int64
	Archive, Prefix                     string
	Contents                            []string
}

type asrSelection struct {
	Active string `json:"active_asr_model"`
}

type asrInstallJob struct {
	cancel   context.CancelFunc
	progress model.ASRDownloadProgress
}

type ASRModelManager struct {
	w        *Workspace
	packages []asrPackage
	client   *http.Client

	mu            sync.Mutex
	selection     asrSelection
	selectionRead bool
	jobs          map[string]*asrInstallJob
	failed        map[string]string
	inUse         map[string]int
	closed        bool
	wg            sync.WaitGroup
}

func NewASRModelManager(w *Workspace) *ASRModelManager {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 45 * time.Second
	transport.Proxy = asrDownloadProxy
	return &ASRModelManager{
		w: w, packages: asrPackages(), client: &http.Client{Transport: transport},
		jobs: make(map[string]*asrInstallJob), failed: make(map[string]string), inUse: make(map[string]int),
	}
}

func (m *ASRModelManager) close() {
	m.mu.Lock()
	m.closed = true
	for _, job := range m.jobs {
		job.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
	m.client.CloseIdleConnections()
}

func (m *ASRModelManager) findPackage(id string) (asrPackage, error) {
	for _, pkg := range m.packages {
		if pkg.ID == id && filepath.IsLocal(id) && id != "." && filepath.Base(id) == id {
			return pkg, nil
		}
	}
	return asrPackage{}, errors.New("找不到此语音识别模型")
}

func (m *ASRModelManager) readSelectionLocked() error {
	if m.selectionRead {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(m.w.root, asrSelectionFile))
	if err == nil {
		err = json.Unmarshal(data, &m.selection)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("读取语音识别模型设置: %w", err)
	}
	m.selectionRead = true
	return nil
}

func (m *ASRModelManager) selectLocked(id string) error {
	if m.selection.Active == id {
		return nil
	}
	selection := asrSelection{Active: id}
	data, err := json.MarshalIndent(selection, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(m.w.root, asrSelectionFile), data); err != nil {
		return fmt.Errorf("保存语音识别模型设置: %w", err)
	}
	m.selection = selection
	return nil
}

func (m *ASRModelManager) openModels(create bool) (*os.Root, error) {
	data, err := os.OpenRoot(m.w.root)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	if create {
		if err := data.Mkdir("models", 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := data.Lstat("models")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("本地模型目录无效")
	}
	return data.OpenRoot("models")
}

func (m *ASRModelManager) installed(pkg asrPackage) (bool, error) {
	models, err := m.openModels(false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer models.Close()
	info, err := models.Lstat(pkg.ID)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("模型文件夹无效")
	}
	installed, err := models.OpenRoot(pkg.ID)
	if err != nil {
		return false, err
	}
	defer installed.Close()
	if err := verifyASRRequired(installed, pkg, true); err != nil {
		return false, err
	}
	return true, nil
}

func (m *ASRModelManager) infoLocked(pkg asrPackage) model.ASRModelInfo {
	info := model.ASRModelInfo{
		ID: pkg.ID, Name: pkg.Name, Description: pkg.Description,
		ModelDir: filepath.Join(m.w.root, "models", pkg.ID), Status: "not_installed",
	}
	if pkg.Unsupported != "" {
		info.Status, info.ErrorMsg = "error", pkg.Unsupported
		return info
	}
	if job := m.jobs[pkg.ID]; job != nil {
		copy := job.progress
		info.Status, info.Progress = copy.Phase, &copy
		return info
	}
	if exists, err := m.installed(pkg); exists {
		info.Status = "ready"
		info.IsActive = m.selection.Active == pkg.ID
	} else if message := m.failed[pkg.ID]; message != "" {
		info.Status, info.ErrorMsg = "error", message
	} else if err != nil {
		info.Status, info.ErrorMsg = "error", err.Error()
	}
	return info
}

func (m *ASRModelManager) ListASRModels() ([]model.ASRModelInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readSelectionLocked(); err != nil {
		return nil, err
	}
	list := make([]model.ASRModelInfo, 0, len(m.packages))
	for _, pkg := range m.packages {
		list = append(list, m.infoLocked(pkg))
	}
	return list, nil
}

func (m *ASRModelManager) acquireActive() (model.ASRModelInfo, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.w.ctx.Err() != nil {
		return model.ASRModelInfo{}, nil, context.Canceled
	}
	if err := m.readSelectionLocked(); err != nil {
		return model.ASRModelInfo{}, nil, err
	}
	pkg, err := m.findPackage(m.selection.Active)
	if err != nil {
		return model.ASRModelInfo{}, nil, errNoActiveASRModel
	}
	info := m.infoLocked(pkg)
	if !info.IsActive {
		return model.ASRModelInfo{}, nil, errNoActiveASRModel
	}
	m.inUse[pkg.ID]++
	release := sync.OnceFunc(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.inUse[pkg.ID]--
	})
	return info, release, nil
}

func (m *ASRModelManager) SetActiveASRModel(id string) error {
	pkg, err := m.findPackage(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	info, err := m.activateLocked(pkg)
	m.mu.Unlock()
	if err == nil {
		m.announceReady(info)
	}
	return err
}

func (m *ASRModelManager) activateLocked(pkg asrPackage) (model.ASRModelInfo, error) {
	if m.closed || m.w.ctx.Err() != nil {
		return model.ASRModelInfo{}, context.Canceled
	}
	if pkg.Unsupported != "" {
		return model.ASRModelInfo{}, errors.New(pkg.Unsupported)
	}
	if err := m.readSelectionLocked(); err != nil {
		return model.ASRModelInfo{}, err
	}
	info := m.infoLocked(pkg)
	if info.Status != "ready" {
		return model.ASRModelInfo{}, errors.New("请先完成此模型的安装")
	}
	if err := m.selectLocked(pkg.ID); err != nil {
		return model.ASRModelInfo{}, err
	}
	info.IsActive = true
	return info, nil
}

func (m *ASRModelManager) DownloadAndEnableASRModel(id, mirror string) error {
	pkg, err := m.findPackage(id)
	if err != nil {
		return err
	}
	if pkg.Unsupported != "" {
		return errors.New(pkg.Unsupported)
	}
	if mirror != "" && mirror != "default" && mirror != "mirror" {
		return errors.New("下载源无效")
	}
	m.mu.Lock()
	if m.closed || m.w.ctx.Err() != nil {
		m.mu.Unlock()
		return context.Canceled
	}
	if m.jobs[id] != nil || m.inUse[id] > 0 {
		m.mu.Unlock()
		return errors.New("此模型已有任务正在使用")
	}
	if err := m.readSelectionLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	if ready, _ := m.installed(pkg); ready {
		info, err := m.activateLocked(pkg)
		m.mu.Unlock()
		if err == nil {
			m.announceReady(info)
		}
		return err
	}
	ctx, cancel := context.WithCancel(m.w.ctx)
	progress := model.ASRDownloadProgress{ModelID: id, Phase: "downloading"}
	m.jobs[id] = &asrInstallJob{cancel: cancel, progress: progress}
	delete(m.failed, id)
	m.wg.Add(1)
	m.mu.Unlock()

	defer m.wg.Done()
	defer cancel()
	update := func(p model.ASRDownloadProgress) { m.updateProgress(id, p) }
	update(progress)
	err = m.installModel(ctx, pkg, mirror == "mirror", update)
	cancelled := err != nil && errors.Is(ctx.Err(), context.Canceled)
	m.mu.Lock()
	progress = m.jobs[id].progress
	delete(m.jobs, id)
	if err != nil && !cancelled {
		m.failed[id] = err.Error()
		progress.Phase, progress.ErrorMsg = "error", err.Error()
	}
	info := m.infoLocked(pkg)
	m.mu.Unlock()
	if err == nil {
		progress.Phase, progress.Percent, progress.BytesPerSecond = "ready", 100, 0
		m.w.emit("asr:download_progress", progress)
		m.announceReady(info)
	} else {
		if !cancelled {
			m.w.emit("asr:download_progress", progress)
		}
		m.w.emit("asr:models_changed", id)
	}
	if cancelled {
		return nil
	}
	return err
}

func (m *ASRModelManager) updateProgress(id string, progress model.ASRDownloadProgress) {
	m.mu.Lock()
	job := m.jobs[id]
	if job != nil {
		job.progress = progress
	}
	m.mu.Unlock()
	if job != nil {
		m.w.emit("asr:download_progress", progress)
	}
}

func (m *ASRModelManager) CancelASRModelDownload(id string) error {
	if _, err := m.findPackage(id); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if job := m.jobs[id]; job != nil {
		job.cancel()
	}
	return nil
}

func (m *ASRModelManager) announceReady(info model.ASRModelInfo) {
	m.w.emit("asr:model_ready", info)
	m.w.emit("asr:models_changed", info.ID)
}

func (m *ASRModelManager) DeleteASRModel(id string) error {
	pkg, err := m.findPackage(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	err = m.deleteLocked(pkg)
	m.mu.Unlock()
	m.w.emit("asr:models_changed", id)
	return err
}

func (m *ASRModelManager) deleteLocked(pkg asrPackage) error {
	if m.closed || m.w.ctx.Err() != nil {
		return context.Canceled
	}
	if m.jobs[pkg.ID] != nil || m.inUse[pkg.ID] > 0 {
		return errors.New("请等待使用此模型的任务完成后再删除")
	}
	if err := m.readSelectionLocked(); err != nil {
		return err
	}
	models, err := m.openModels(false)
	if errors.Is(err, os.ErrNotExist) {
		return m.clearSelectionLocked(pkg.ID)
	}
	if err != nil {
		return err
	}
	defer models.Close()
	info, err := models.Lstat(pkg.ID)
	if errors.Is(err, os.ErrNotExist) {
		return m.clearSelectionLocked(pkg.ID)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("模型目录无效，无法安全删除")
	}
	staged := ".asr-remove-" + uuid.NewString()
	if err := models.Rename(pkg.ID, staged); err != nil {
		return fmt.Errorf("移除模型目录: %w", err)
	}
	if err := m.clearSelectionLocked(pkg.ID); err != nil {
		return errors.Join(err, models.Rename(staged, pkg.ID))
	}
	if err := models.RemoveAll(staged); err != nil {
		return fmt.Errorf("清理模型文件: %w", err)
	}
	return nil
}

func (m *ASRModelManager) clearSelectionLocked(id string) error {
	if m.selection.Active == id {
		if err := m.selectLocked(""); err != nil {
			return err
		}
	}
	delete(m.failed, id)
	return nil
}

func (m *ASRModelManager) installModel(ctx context.Context, pkg asrPackage, mirror bool, update func(model.ASRDownloadProgress)) error {
	if mirror && len(pkg.MirrorFiles) != 0 {
		pkg.Files = pkg.MirrorFiles
	}
	models, err := m.openModels(true)
	if err != nil {
		return err
	}
	defer models.Close()
	staged := ".asr-install-" + uuid.NewString()
	if err := models.Mkdir(staged, 0700); err != nil {
		return err
	}
	defer func() {
		if err := models.RemoveAll(staged); err != nil {
			m.w.report(fmt.Errorf("清理临时模型文件: %w", err))
		}
	}()
	files, err := models.OpenRoot(staged)
	if err != nil {
		return err
	}
	legacy := ""
	if pkg.ID == "sense-voice-small" {
		legacy = m.senseVoiceLegacyDir()
	}
	if legacy != "" {
		update(model.ASRDownloadProgress{ModelID: pkg.ID, Phase: "extracting"})
		err = copyLegacySenseVoice(ctx, legacy, files)
	} else {
		err = m.downloadPackage(ctx, pkg, mirror, files, update)
	}
	if err == nil {
		err = verifyASRRequired(files, pkg, legacy != "")
	}
	if err := errors.Join(err, files.Close()); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.promoteLocked(models, pkg.ID, staged)
}

func (m *ASRModelManager) promoteLocked(models *os.Root, id, staged string) error {
	info, err := models.Lstat(id)
	backup := ""
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("模型目录无效，无法安全安装")
		}
		backup = ".asr-replaced-" + uuid.NewString()
		if err := models.Rename(id, backup); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	restoreBackup := func() error {
		if backup != "" {
			return models.Rename(backup, id)
		}
		return nil
	}
	if err := models.Rename(staged, id); err != nil {
		return errors.Join(err, restoreBackup())
	}
	if err := m.selectLocked(id); err != nil {
		if rollbackErr := models.Rename(id, staged); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return errors.Join(err, restoreBackup())
	}
	if backup != "" {
		if err := models.RemoveAll(backup); err != nil {
			m.w.report(fmt.Errorf("清理旧模型目录: %w", err))
		}
	}
	return nil
}
