package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sort"

	"ci-trainer/internal/db"
	"ci-trainer/internal/media"
	"ci-trainer/internal/model"
)

// ASR reads two independent mono spans per pair. Present the same samples on
// one shared timeline for both range requests and exports, without duplicating
// the cache on disk. A trailing interpretation is paired with source silence.
type simultaneousTrack struct {
	pcm        io.ReaderAt
	dataOffset int64
	segments   []model.Segment
	kind       string
	header     [reviewWAVHeaderLen]byte
	frameBytes int64
}

func validTrack(kind string) bool {
	return kind == "stereo" || kind == "source" || kind == "target"
}

func newSimultaneousTrack(wave *reviewWave, segments []model.Segment, kind string) (*io.SectionReader, error) {
	if !validTrack(kind) || len(segments) == 0 {
		return nil, errors.New("同传回听声道无效")
	}
	last := segments[len(segments)-1]
	duration := last.SourceStartMs - segments[0].SourceStartMs + last.TargetDurationMs
	t := &simultaneousTrack{pcm: wave.file, dataOffset: wave.dataOffset, segments: segments, kind: kind, frameBytes: media.PCMFrameBytes}
	if wave.compressed {
		t.pcm = &mp3ReviewReader{ctx: wave.ctx, path: wave.file.Name(), samples: wave.samples}
	}
	if kind == "stereo" {
		t.frameBytes *= 2
	}
	if duration <= 0 || duration > media.MaxWAVPCMSize/t.frameBytes/reviewSamplesPerMs {
		return nil, errors.New("同传音频时长超出 WAV 支持范围")
	}
	size := duration * reviewSamplesPerMs * t.frameBytes
	if kind == "stereo" {
		t.header = media.StereoWAVHeader(uint32(size))
	} else {
		t.header = media.WAVHeader(uint32(size))
	}
	return io.NewSectionReader(t, 0, reviewWAVHeaderLen+size), nil
}

// HTTP byte ranges need not start or end on PCM frame boundaries.
func (t *simultaneousTrack) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("同传回听位置无效")
	}
	n := 0
	if off < reviewWAVHeaderLen {
		n = copy(p, t.header[off:])
		off += int64(n)
	}
	off -= reviewWAVHeaderLen
	const blockFrames = 4096
	var left, right [blockFrames * media.PCMFrameBytes]byte
	var paired [blockFrames * media.PCMFrameBytes * 2]byte
	for n < len(p) {
		frame, skip := off/t.frameBytes, off%t.frameBytes
		at := frame/reviewSamplesPerMs + t.segments[0].SourceStartMs
		i := sort.Search(len(t.segments), func(i int) bool {
			return t.segments[i].SourceStartMs+t.segments[i].TargetDurationMs > at
		})
		if i == len(t.segments) {
			return n, io.EOF
		}
		seg := t.segments[i]
		local := frame - (seg.SourceStartMs-t.segments[0].SourceStartMs)*reviewSamplesPerMs
		frames := min(int64(blockFrames), seg.TargetDurationMs*reviewSamplesPerMs-local, (skip+int64(len(p)-n)+t.frameBytes-1)/t.frameBytes)
		if local < 0 || frames <= 0 {
			return n, errors.New("同传音频区间不连续")
		}
		sourceLen := (seg.SourceEndMs - seg.SourceStartMs) * reviewSamplesPerMs
		read := func(dst []byte, start int64) error {
			_, err := t.pcm.ReadAt(dst, t.dataOffset+(start+local)*media.PCMFrameBytes)
			return err
		}
		if t.kind != "target" {
			voiced := min(frames, max(0, sourceLen-local)) * media.PCMFrameBytes
			if voiced > 0 {
				if err := read(left[:voiced], seg.MergedSourceEndSample-sourceLen); err != nil {
					return n, err
				}
			}
			clear(left[voiced : frames*media.PCMFrameBytes])
		}
		if t.kind != "source" {
			if err := read(right[:frames*media.PCMFrameBytes], seg.MergedSourceEndSample); err != nil {
				return n, err
			}
		}
		data := left[:]
		if t.kind == "target" {
			data = right[:]
		} else if t.kind == "stereo" {
			for j := range frames {
				copy(paired[j*4:j*4+2], left[j*2:j*2+2])
				copy(paired[j*4+2:j*4+4], right[j*2:j*2+2])
			}
			data = paired[:]
		}
		written := copy(p[n:], data[skip:frames*t.frameBytes])
		n += written
		off += int64(written)
	}
	return n, nil
}

func (s *ReviewService) SimultaneousURL(sessionID, kind string) (string, error) {
	if !validID(sessionID) || !validTrack(kind) {
		return "", errors.New("同传回听参数无效")
	}
	return s.w.mediaURL("sim-"+kind, sessionID), nil
}

func (w *Workspace) simultaneousCache(ctx context.Context, id string) (*reviewWave, []model.Segment, error) {
	session, err := db.Session(ctx, w.db, id)
	if err != nil {
		return nil, nil, missing(err, "练习")
	}
	if session.PracticeMode != model.Simultaneous || session.Status != "completed" {
		return nil, nil, errors.New("请先结束同传练习")
	}
	segments, err := db.Segments(ctx, w.db, id)
	if err != nil {
		return nil, nil, err
	}
	wave, err := w.cachedReviewAudio(session, segments)
	if err == nil {
		wave.ctx = ctx
	}
	return wave, segments, err
}

func (w *Workspace) serveSimultaneous(res http.ResponseWriter, req *http.Request, id, kind string) {
	wave, segments, err := w.simultaneousCache(req.Context(), id)
	if err != nil {
		http.NotFound(res, req)
		return
	}
	defer wave.file.Close()
	track, err := newSimultaneousTrack(wave, segments, kind)
	info, statErr := wave.file.Stat()
	if err != nil || statErr != nil {
		http.NotFound(res, req)
		return
	}
	res.Header().Set("Content-Type", "audio/wav")
	res.Header().Set("Cache-Control", "no-cache")
	res.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(res, req, kind+".wav", info.ModTime(), track)
}
