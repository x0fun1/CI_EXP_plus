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
	"time"

	"ci-trainer/internal/db"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Workspace owns the database and the files managed by one application instance.
type Workspace struct {
	root         string
	db           *sql.DB
	ctx          context.Context
	wails        context.Context
	cancel       context.CancelFunc
	files        sync.Mutex
	key          sync.Mutex
	startup      sync.Mutex
	trashCleanup sync.WaitGroup
	models       *ASRModelManager
	review       *ReviewService
	mediaBase    string
	mediaServer  *http.Server
}

func OpenWorkspace(root string) (*Workspace, error) {
	if root == "" {
		root = os.Getenv("CI_TRAINER_DATA_DIR")
	}
	if root == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(config, "CITrainer")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{root, filepath.Join(root, "sessions")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := db.Open(ctx, filepath.Join(root, "data.db"))
	if err != nil {
		cancel()
		return nil, err
	}
	w := &Workspace{root: root, db: conn, ctx: ctx, cancel: cancel}
	w.models = NewASRModelManager(w)
	w.review = NewReviewService(w)
	return w, nil
}

func (w *Workspace) ASRModels() *ASRModelManager { return w.models }
func (w *Workspace) Reviews() *ReviewService     { return w.review }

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
	// Startup may still be cleaning the trash or registering its ticker.
	w.startup.Lock()
	w.startup.Unlock()
	w.trashCleanup.Wait()
	if w.mediaServer != nil {
		w.mediaServer.Close()
	}
	w.review.close()
	w.models.close()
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

// The temporary file must be on the same volume as its final name.
func writeAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".ci-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
