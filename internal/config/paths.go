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

	"ci-trainer/internal/fileio"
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
	LegacyDataDir     string
	LegacyLibraryDir  string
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
	if runtime.GOOS == "darwin" && isMacAppExecutable(executable) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("定位 macOS 用户数据目录: %w", err)
		}
		return macBundlePaths(executable, home, macInstallUsesApplicationSupport), nil
	}
	return &Paths{AppRoot: root, DataDir: filepath.Join(root, "data"), DefaultLibraryDir: filepath.Join(root, "library")}, nil
}

func macBundlePaths(executable, home string, requiresSupport func(string) bool) *Paths {
	root := executableDirectory(executable)
	supportRoot := filepath.Join(home, "Library", "Application Support", "CI_EXP_plus")
	portableData := filepath.Join(root, "data")
	supportData := filepath.Join(supportRoot, "data")
	// Once Application Support owns a database, keep it authoritative even if
	// an older portable database is still next to the app bundle. When Support
	// has only partial state and a portable store exists, keep the established
	// portable fallback so initialization does not merge two independent stores.
	supportHasDatabase := hasEntry(supportData, "data.db")
	if !requiresSupport(root) && (!hasAppData(supportData) || (hasAppData(portableData) && !supportHasDatabase)) {
		return &Paths{AppRoot: root, DataDir: portableData, DefaultLibraryDir: filepath.Join(root, "library")}
	}
	return &Paths{
		AppRoot: supportRoot, DataDir: supportData,
		DefaultLibraryDir: filepath.Join(supportRoot, "library"),
		LegacyDataDir:     portableData, LegacyLibraryDir: filepath.Join(root, "library"),
	}
}

func isMacAppExecutable(executable string) bool {
	dir := filepath.Dir(executable)
	contents := filepath.Dir(dir)
	bundle := filepath.Dir(contents)
	return filepath.Base(dir) == "MacOS" && filepath.Base(contents) == "Contents" && strings.EqualFold(filepath.Ext(bundle), ".app")
}

func macInstallUsesApplicationSupport(root string) bool {
	for _, systemRoot := range []string{string(filepath.Separator) + "Applications", filepath.Join(string(filepath.Separator), "System", "Applications")} {
		if Within(systemRoot, root) {
			return true
		}
	}
	probe, err := os.CreateTemp(root, ".ci-write-check-*")
	if err != nil {
		return true
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return true
	}
	if err := os.Remove(name); err != nil {
		return true
	}
	return false
}

func hasEntry(directory, name string) bool {
	_, err := os.Lstat(filepath.Join(directory, name))
	// An unreadable or malformed existing path is still a reason to avoid
	// silently switching to a different store.
	return !errors.Is(err, os.ErrNotExist)
}

func hasAppData(dataDir string) bool {
	// Treat every user-owned state directory and standalone setting as data.
	// In particular, settings, installed tools, and database snapshots can
	// outlive data.db after a partial upgrade and must keep the existing root
	// selected when a writable app bundle moves between locations.
	for _, name := range []string{
		"data.db", "config.json", "settings.json", "asr-models.json",
		"credentials.key", "material-library-preferences.json",
		"sessions", "models", "bin", "backups",
	} {
		if hasEntry(dataDir, name) {
			return true
		}
	}
	return false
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
	redirectedLegacyDefault := false
	if current.LibraryPath != "" {
		if !filepath.IsAbs(current.LibraryPath) {
			return errors.New("配置中的素材库位置必须是绝对路径")
		}
		current.LibraryPath = filepath.Clean(current.LibraryPath)
		if p.LegacyLibraryDir != "" && SameDirectory(current.LibraryPath, p.LegacyLibraryDir) {
			// Older portable releases could persist the old default as an
			// absolute path. The verified migration copied that library into the
			// new default location, so keep the setting relocatable from here on.
			current.LibraryPath = ""
			redirectedLegacyDefault = true
		} else {
			library = current.LibraryPath
		}
	}
	if err := os.MkdirAll(library, 0700); err != nil {
		return fmt.Errorf("无法创建素材库 %s: %w", library, err)
	}
	if err := p.checkLibrary(library); err != nil {
		return err
	}
	if first || redirectedLegacyDefault {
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
	if err := fileio.WriteAtomic(filepath.Join(p.DataDir, settingsFile), append(data, '\n')); err != nil {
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
