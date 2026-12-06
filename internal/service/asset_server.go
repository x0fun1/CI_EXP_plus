package service

import (
	"errors"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ci-trainer/internal/db"
	"github.com/google/uuid"
)

// Wails' Windows asset bridge buffers responses. A loopback HTTP listener lets
// the native media element stream and seek in the original file with byte ranges.
func (w *Workspace) StartMedia() error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	token := uuid.NewString()
	w.mediaBase = "http://" + listener.Addr().String() + "/" + token
	w.mediaServer = &http.Server{Handler: w.mediaHandler(token, listener.Addr().String()), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := w.mediaServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			w.report(err)
		}
	}()
	return nil
}

func (w *Workspace) mediaURL(kind, id string) string {
	return w.mediaBase + "/media/" + kind + "/" + id
}

func (w *Workspace) mediaHandler(token, host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /"+token+"/media/{kind}/{id}", func(res http.ResponseWriter, req *http.Request) {
		kind, id := req.PathValue("kind"), req.PathValue("id")
		if req.Host != host || !validID(id) {
			http.NotFound(res, req)
			return
		}
		var path string
		switch kind {
		case "source", "preview":
			session, err := db.Session(req.Context(), w.db, id)
			if err == nil {
				path = session.MediaPath
				if kind == "preview" {
					path = filepath.Join(w.sessionDir(id), previewName(session.MediaType))
				}
			}
		case "recording":
			segment, err := db.Segment(req.Context(), w.db, id)
			if err == nil {
				path = segment.TargetAudioPath
			}
		}
		if path == "" {
			http.NotFound(res, req)
			return
		}
		file, err := os.Open(path)
		if err != nil {
			http.NotFound(res, req)
			return
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			http.NotFound(res, req)
			return
		}
		res.Header().Set("Cache-Control", "no-cache")
		res.Header().Set("X-Content-Type-Options", "nosniff")
		res.Header().Set("Content-Type", mediaMIME(filepath.Ext(path)))
		http.ServeContent(res, req, filepath.Base(path), stat.ModTime(), file)
	})
	return mux
}

func mediaMIME(ext string) string {
	switch strings.ToLower(ext) {
	case ".m4a":
		return "audio/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".flac":
		return "audio/flac"
	case ".wav":
		return "audio/wav"
	case ".webm":
		return "video/webm"
	case ".opus":
		return "audio/ogg"
	}
	if mimeType := mime.TypeByExtension(ext); mimeType != "" {
		return mimeType
	}
	return "application/octet-stream"
}
