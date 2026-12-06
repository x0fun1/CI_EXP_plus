package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const settingsFile = "config.json"

type settings struct {
	LibraryPath    string `json:"library_path"`
	ActiveASRModel string `json:"active_asr_model"`
}

// Paths owns the portable layout and serializes all updates to config.json.
type Paths struct {
	AppRoot           string
	DataDir           string
	DefaultLibraryDir string
	mu                sync.RWMutex
	settings          settings
}

// FromExecutable resolves the application root. An explicit data override keeps
// development runs and existing test fixtures entirely inside their own root.
func FromExecutable(executable, dataOverride string) (*Paths, error) {
	if dataOverride != "" {
		root, err := filepath.Abs(dataOverride)
		if err != nil {
			return nil, err
		}
		return &Paths{AppRoot: root, DataDir: root, DefaultLibraryDir: filepath.Join(root, "materials")}, nil
	}
	if !filepath.IsAbs(executable) {
		return nil, errors.New("无法定位应用程序目录")
	}
	root := executableDirectory(executable)
	return &Paths{AppRoot: root, DataDir: filepath.Join(root, "data"), DefaultLibraryDir: filepath.Join(root, "library")}, nil
}

func executableDirectory(executable string) string {
	dir := filepath.Dir(executable)
	contents := filepath.Dir(dir)
	bundle := filepath.Dir(contents)
	if filepath.Base(dir) == "MacOS" && filepath.Base(contents) == "Contents" && strings.EqualFold(filepath.Ext(bundle), ".app") {
		return filepath.Dir(bundle)
	}
	return dir
}

func (p *Paths) Initialize() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, dir := range []string{p.DataDir, filepath.Join(p.DataDir, "sessions"), filepath.Join(p.DataDir, "models")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("无法创建软件数据目录 %s：请将应用放在可写目录后重试: %w", dir, err)
		}
	}
	path := filepath.Join(p.DataDir, settingsFile)
	var current settings
	data, err := os.ReadFile(path)
	first := errors.Is(err, os.ErrNotExist)
	switch {
	case first:
		// Older versions kept model selection in a separate file. Leave that
		// file untouched; once config.json exists it is the source of truth.
		if previous, err := os.ReadFile(filepath.Join(p.DataDir, "asr-models.json")); err == nil {
			var old settings
			if json.Unmarshal(previous, &old) == nil {
				current.ActiveASRModel = old.ActiveASRModel
			}
		}
	case err != nil:
		return fmt.Errorf("读取存储设置: %w", err)
	default:
		if err := json.Unmarshal(data, &current); err != nil {
			return fmt.Errorf("读取存储设置 %s: %w", path, err)
		}
	}
	library := p.DefaultLibraryDir
	if current.LibraryPath != "" {
		if !filepath.IsAbs(current.LibraryPath) {
			return errors.New("配置中的素材库位置必须是绝对路径")
		}
		current.LibraryPath = filepath.Clean(current.LibraryPath)
		library = current.LibraryPath
	}
	if err := os.MkdirAll(library, 0700); err != nil {
		return fmt.Errorf("无法创建素材库 %s: %w", library, err)
	}
	if err := p.checkLibrary(library); err != nil {
		return err
	}
	if first {
		return p.saveLocked(current)
	}
	p.settings = current
	return nil
}

func (p *Paths) LibraryDir() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.settings.LibraryPath == "" {
		return p.DefaultLibraryDir
	}
	return p.settings.LibraryPath
}

func (p *Paths) SetLibraryDir(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("素材库位置必须是绝对路径")
	}
	path = filepath.Clean(path)
	if err := p.checkLibrary(path); err != nil {
		return err
	}
	// Represent the default as an empty value so moving the app with both
	// folders keeps the default library relative to the new executable.
	if SameDirectory(path, p.DefaultLibraryDir) {
		path = ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.settings
	next.LibraryPath = path
	if next == p.settings {
		return nil
	}
	return p.saveLocked(next)
}

func (p *Paths) ActiveASRModel() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.settings.ActiveASRModel
}

func (p *Paths) SetActiveASRModel(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.settings
	next.ActiveASRModel = id
	if next == p.settings {
		return nil
	}
	return p.saveLocked(next)
}

func (p *Paths) saveLocked(next settings) error {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(p.DataDir, ".config-*")
	if err != nil {
		return fmt.Errorf("保存存储设置: %w", err)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("保存存储设置: %w", err)
	}
	if err := os.Rename(f.Name(), filepath.Join(p.DataDir, settingsFile)); err != nil {
		return fmt.Errorf("保存存储设置: %w", err)
	}
	p.settings = next
	return nil
}

func (p *Paths) checkLibrary(path string) error {
	library, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("读取素材库目录: %w", err)
	}
	data, err := filepath.EvalSymlinks(p.DataDir)
	if err != nil {
		return fmt.Errorf("读取软件数据目录: %w", err)
	}
	// Only explicitly isolated workspaces keep their historical materials
	// folder under the data directory.
	if p.AppRoot == p.DataDir && SameDirectory(path, p.DefaultLibraryDir) {
		if rel, err := filepath.Rel(data, library); err == nil && rel == "materials" {
			return nil
		}
	}
	if Within(data, library) || Within(library, data) {
		return errors.New("素材库不能与软件数据目录重叠")
	}
	return nil
}

func SameDirectory(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b)) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// Within includes equality. Accept only relative paths that cannot leave root.
func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
