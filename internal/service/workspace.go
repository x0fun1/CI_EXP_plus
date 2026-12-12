package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"ci-trainer/internal/config"
	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Workspace owns the database and the files managed by one application instance.
type Workspace struct {
	root              string
	paths             *config.Paths
	db                *sql.DB
	ctx               context.Context
	wails             context.Context
	cancel            context.CancelFunc
	files             sync.Mutex
	libraryUsage      libraryUsage // guarded by files
	libraryRead       sync.RWMutex
	libraryMigrating  atomic.Bool
	simCapturePending atomic.Bool

	startup      sync.Mutex
	trashCleanup sync.WaitGroup
	cueMu        sync.Mutex
	cueTasks     map[string]*cueAnalysisTask
	cueAnalysis  sync.WaitGroup
	cueClosing   bool
	models       *ASRModelManager
	review       *ReviewService
	runtimeDeps  *RuntimeDependencyService
	mediaBase    string
	mediaServer  *http.Server
}

func OpenWorkspace(root string) (*Workspace, error) {
	if root == "" {
		root = os.Getenv("CI_TRAINER_DATA_DIR")
	}
	var executable, legacyRoot string
	if root == "" {
		var err error
		executable, err = os.Executable()
		if err != nil {
			return nil, err
		}
		// Read the old location only to import a previous installation. All
		// writes, including cache and model files, go to the portable layout.
		if previous, err := os.UserConfigDir(); err == nil {
			legacyRoot = filepath.Join(previous, "CITrainer")
		}
	}
	paths, err := config.FromExecutable(executable, root)
	if err != nil {
		return nil, err
	}
	if root == "" && paths.LegacyDataDir != "" {
		if info, err := os.Lstat(filepath.Join(paths.LegacyDataDir, "data.db")); err == nil && info.Mode().IsRegular() {
			legacyRoot = paths.LegacyDataDir
		}
	}
	return openWorkspacePaths(paths, legacyRoot)
}

func openWorkspacePaths(paths *config.Paths, legacyRoot string) (*Workspace, error) {
	ctx, cancel := context.WithCancel(context.Background())
	if err := importLegacyWorkspace(ctx, paths, legacyRoot); err != nil {
		cancel()
		return nil, err
	}
	if err := paths.Initialize(); err != nil {
		cancel()
		return nil, err
	}
	conn, err := db.Open(ctx, filepath.Join(paths.DataDir, "data.db"))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("无法打开便携数据库 %s: %w", paths.DataDir, err)
	}
	w := &Workspace{root: paths.DataDir, paths: paths, db: conn, ctx: ctx, cancel: cancel, cueTasks: make(map[string]*cueAnalysisTask)}
	media.SetManagedToolDirectory(filepath.Join(paths.DataDir, "bin"))
	if err := w.normalizeStoredPaths(ctx, legacyRoot); err != nil {
		cancel()
		conn.Close()
		return nil, fmt.Errorf("升级本地素材与练习路径: %w", err)
	}
	w.models = NewASRModelManager(w)
	w.review = NewReviewService(w)
	w.runtimeDeps = NewRuntimeDependencyService(w)
	return w, nil
}

func (w *Workspace) ASRModels() *ASRModelManager                    { return w.models }
func (w *Workspace) Reviews() *ReviewService                        { return w.review }
func (w *Workspace) RuntimeDependencies() *RuntimeDependencyService { return w.runtimeDeps }
func (w *Workspace) DataDir() string                                { return w.paths.DataDir }
func (w *Workspace) IsLibraryMigrating() bool                       { return w.libraryMigrating.Load() }

// A normal window close must wait for the unsaved part of the current
// simultaneous recording. The renderer retries Quit after the WAV commit.
func (w *Workspace) BeforeClose(ctx context.Context) bool {
	if w.IsLibraryMigrating() {
		return true
	}
	if w.simCapturePending.Load() {
		runtime.EventsEmit(ctx, "practice:close")
		return true
	}
	return false
}

func (w *Workspace) lockLibraryRead(ctx context.Context) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.libraryRead.TryRLock() {
			if err := ctx.Err(); err != nil {
				w.libraryRead.RUnlock()
				return err
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *Workspace) ResolveMaterialAbsPath(storedPath string) (string, error) {
	local, err := filepath.Localize(storedPath)
	if err != nil || local == "." {
		return "", errors.New("素材相对路径无效")
	}
	configured := w.paths.LibraryDir()
	library, err := filepath.EvalSymlinks(configured)
	if err != nil {
		return "", fmt.Errorf("读取素材库目录: %w", err)
	}
	path := filepath.Join(configured, local)
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	if !config.Within(library, resolved) {
		return "", errors.New("素材路径指向素材库外部")
	}
	return path, nil
}

func (w *Workspace) Start(ctx context.Context) {
	w.startup.Lock()
	defer w.startup.Unlock()
	if w.ctx.Err() != nil {
		return
	}
	w.wails = ctx
	materials := NewMaterialService(w)
	w.cleanExpiredTrash(materials)
	if w.ctx.Err() != nil {
		return
	}
	w.trashCleanup.Go(func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-w.ctx.Done():
				return
			case <-ticker.C:
				w.cleanExpiredTrash(materials)
			}
		}
	})
}

func (w *Workspace) cleanExpiredTrash(materials *MaterialService) {
	if err := materials.AutoCleanExpiredTrash(); err != nil && w.ctx.Err() == nil {
		w.report(fmt.Errorf("清理过期回收站项目: %w", err))
	}
}

func (w *Workspace) Close() {
	w.cancel()
	w.cueMu.Lock()
	w.cueClosing = true
	for _, task := range w.cueTasks {
		task.cancel()
	}
	w.cueMu.Unlock()
	w.cueAnalysis.Wait()
	// Startup may still be cleaning the trash or registering its ticker.
	w.startup.Lock()
	defer w.startup.Unlock()
	w.trashCleanup.Wait()
	if w.mediaServer != nil {
		w.mediaServer.Close()
	}
	w.review.close()
	w.models.close()
	if w.runtimeDeps != nil {
		w.runtimeDeps.close()
	}
	if err := w.db.Close(); err != nil {
		w.report(err)
	}
}

func (w *Workspace) report(err error) {
	if w.wails != nil {
		runtime.LogError(w.wails, err.Error())
		return
	}
	log.Print(err)
}

func (w *Workspace) emit(event string, value any) {
	if w.wails != nil && w.ctx.Err() == nil {
		runtime.EventsEmit(w.wails, event, value)
	}
}

func (w *Workspace) sessionDir(id string) string {
	return filepath.Join(w.root, "sessions", id)
}

func validID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func missing(err error, item string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("找不到%s", item)
	}
	return err
}

func changed(result sql.Result, err error, item string) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return fmt.Errorf("找不到%s", item)
	}
	return err
}
