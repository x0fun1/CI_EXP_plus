package main

import (
	"ci-trainer/internal/asr"
	"ci-trainer/internal/service"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var embedded embed.FS

func main() {
	if len(os.Args) > 1 && os.Args[1] == asr.WorkerFlag {
		if err := asr.RunNative(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if os.Getenv("CI_TRAINER_DATA_DIR") == "" {
			showStartupError(err)
		}
		os.Exit(1)
	}
}

func run() error {
	assets, err := fs.Sub(embedded, "frontend/dist")
	if err != nil {
		return err
	}
	workspace, err := service.OpenWorkspace("")
	if err != nil {
		return err
	}
	defer workspace.Close()
	if err := workspace.StartMedia(); err != nil {
		return fmt.Errorf("启动本地媒体服务: %w", err)
	}
	return wails.Run(&options.App{
		Title: "交传练习室", Width: 1280, Height: 880, MinWidth: 860, MinHeight: 660,
		BackgroundColour: options.NewRGB(2, 6, 23), AssetServer: &assetserver.Options{Assets: assets},
		DragAndDrop:        &options.DragAndDrop{EnableFileDrop: true},
		SingleInstanceLock: &options.SingleInstanceLock{UniqueId: "B75D98DC-E3A5-4393-BD6B-C27E25E01170"},
		Windows: &windows.Options{Theme: windows.Dark,
			WebviewUserDataPath: filepath.Join(workspace.DataDir(), "webview")},
		OnStartup:     workspace.Start,
		OnBeforeClose: func(context.Context) bool { return workspace.IsLibraryMigrating() },
		Bind: []any{
			service.NewSessionService(workspace), service.NewMaterialService(workspace), service.NewSegmentService(workspace), service.NewConfigService(workspace),
			service.NewLLMService(workspace), service.NewExportService(workspace),
			workspace.ASRModels(), workspace.Reviews(), workspace.RuntimeDependencies(), service.NewStorageService(workspace),
		},
	})
}
