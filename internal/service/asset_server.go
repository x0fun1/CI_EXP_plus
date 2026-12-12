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
		var file *os.File
		switch kind {
		case "sim-stereo", "sim-source", "sim-target":
			w.serveSimultaneous(res, req, id, strings.TrimPrefix(kind, "sim-"))
			return
		case "source", "preview":
			session, err := db.Session(req.Context(), w.db, id)
			if err == nil {
				// The path and open handle must refer to the same active library.
				w.libraryRead.RLock()
				if kind == "source" {
					file, _ = w.openSessionSource(session)
				} else if _, err := w.checkedSessionSource(session); err == nil {
					file, _ = os.Open(filepath.Join(w.sessionDir(id), previewName(session.MediaType)))
				}
				w.libraryRead.RUnlock()
			}
		case "recording":
			segment, err := db.Segment(req.Context(), w.db, id)
			if err == nil {
				file, _ = os.Open(w.recordingPath(segment))
			}
		}
		if file == nil {
			http.NotFound(res, req)
			return
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			http.NotFound(res, req)
			return
		}
		name := filepath.Base(file.Name())
		res.Header().Set("Cache-Control", "no-cache")
		res.Header().Set("X-Content-Type-Options", "nosniff")
		res.Header().Set("Content-Type", mediaMIME(filepath.Ext(name)))
		http.ServeContent(res, req, name, stat.ModTime(), file)
	})
	return mux
}

func mediaMIME(ext string) string {
	switch strings.ToLower(ext) {
	case ".mp3", ".mp2":
		return "audio/mpeg"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".m4v", ".mp4":
		return "video/mp4"
	case ".oga", ".ogg", ".opus":
		return "audio/ogg"
	case ".aac":
		return "audio/aac"
	case ".weba":
		return "audio/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".flac":
		return "audio/flac"
	case ".wav", ".wave":
		return "audio/wav"
	case ".webm":
		return "video/webm"
	}
	if mimeType := mime.TypeByExtension(ext); mimeType != "" {
		return mimeType
	}
	return "application/octet-stream"
}
