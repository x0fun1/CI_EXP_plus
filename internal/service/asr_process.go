package service

import (
	"ci-trainer/internal/asr"
	"ci-trainer/internal/media"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type asrModel struct {
	directory string
	model     string
	tokens    string
}

type nativeASR struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	encoder *json.Encoder
	decoder *json.Decoder
	stderr  diagnosticTail
}

type diagnosticTail struct {
	mu   sync.Mutex
	data string
}

func (d *diagnosticTail) Write(data []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	const limit = 4096
	d.data += string(data)
	if len(d.data) > limit {
		d.data = d.data[len(d.data)-limit:]
	}
	return len(data), nil
}

func (d *diagnosticTail) message() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(d.data, "�"))
}

func openNative(parent, deadline context.Context, model asrModel) (*nativeASR, error) {
	if err := deadline.Err(); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Use relative model names with the model directory as the child working
	// directory. Some native Windows builds cannot open non-ASCII absolute paths.
	threads := min(4, runtime.GOMAXPROCS(0))
	cmd := media.Command(parent, exe, asr.WorkerFlag, model.model, model.tokens, strconv.Itoa(threads))
	cmd.Dir = model.directory
	proc := &nativeASR{cmd: cmd}
	cmd.Stderr = &proc.stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stdout.Close()
		return nil, err
	}
	proc.stdin = stdin
	proc.decoder = json.NewDecoder(stdout)
	proc.encoder = json.NewEncoder(stdin)
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	stop := proc.killOnCancel(deadline)
	var ready asr.Response
	err = proc.decoder.Decode(&ready)
	stop()
	if err != nil || ready.Error != "" || deadline.Err() != nil {
		proc.close()
		if err := deadline.Err(); err != nil {
			return nil, err
		}
		if ready.Error != "" {
			return nil, proc.failure(ready.Error, err)
		}
		return nil, proc.failure("SenseVoice-Small 启动失败", err)
	}
	return proc, nil
}

func (p *nativeASR) recognize(ctx context.Context, span asr.Request) (string, error) {
	stop := p.killOnCancel(ctx)
	defer stop()
	if err := p.encoder.Encode(span); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", p.failure("无法提交音频至 SenseVoice-Small", err)
	}
	var response asr.Response
	if err := p.decoder.Decode(&response); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", p.failure("SenseVoice-Small 进程中止", err)
	}
	if response.Error != "" {
		return "", errors.New(response.Error)
	}
	return response.Text, ctx.Err()
}

func (p *nativeASR) killOnCancel(ctx context.Context) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		p.kill()
		close(done)
	})
	return func() {
		// A scheduled cancellation must finish before the request's caller can
		// return the process to the resident cache.
		if !stop() {
			<-done
		}
	}
}

func (p *nativeASR) failure(message string, cause error) error {
	if details := p.stderr.message(); details != "" {
		return fmt.Errorf("%s: %s", message, details)
	}
	if cause != nil {
		return fmt.Errorf("%s: %w", message, cause)
	}
	return errors.New(message)
}

func (p *nativeASR) kill() { _ = p.cmd.Process.Kill() }

func (p *nativeASR) close() {
	_ = p.stdin.Close()
	force := time.AfterFunc(2*time.Second, p.kill)
	_ = p.cmd.Wait()
	force.Stop()
}
