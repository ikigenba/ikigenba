// Package seam provides the environmental dependencies of one sandbox run.
package seam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// Cmd describes one program invocation.
type Cmd struct {
	Path string
	Args []string
	Dir  string
	Env  []string // nil inherits the sandbox process's environment.
}

// Result holds captured output and the program's exit status.
type Result struct {
	Stdout   []byte
	Output   []byte
	ExitCode int
}

// Runner runs a program to completion and captures its output.
type Runner func(context.Context, Cmd) (Result, error)

// StreamRunner runs a program while delivering its standard output to a writer.
type StreamRunner func(context.Context, Cmd, io.Writer) (Result, error)

// Deps supplies the environmental dependencies of one CLI invocation.
type Deps struct {
	Dir    string
	EUID   int
	Getenv func(string) string
	Exec   Runner
	Stream StreamRunner
}

// Exec runs cmd and captures its standard output separately from combined output.
func Exec(ctx context.Context, cmd Cmd) (Result, error) { return run(ctx, cmd, nil) }

// Stream runs cmd, streams standard output, and captures standard error.
func Stream(ctx context.Context, cmd Cmd, stdout io.Writer) (Result, error) {
	return run(ctx, cmd, stdout)
}

type capture struct {
	mu            sync.Mutex
	out, combined bytes.Buffer
}

func (c *capture) write(p []byte, standard bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.combined.Write(p)
	if standard {
		c.out.Write(p)
	}
}

type captureWriter struct {
	capture  *capture
	standard bool
}

func (w captureWriter) Write(p []byte) (int, error) {
	w.capture.write(p, w.standard)
	return len(p), nil
}

type streamWriter struct {
	writer io.Writer
	cancel context.CancelFunc
	err    error
}

func (w *streamWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.err = err
		w.cancel()
	}
	return n, err
}

func run(ctx context.Context, cmd Cmd, stdout io.Writer) (Result, error) {
	if cmd.Dir == "" {
		return Result{}, errors.New("empty working directory")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	process, childOut, childErr, err := start(cmd)
	if err != nil {
		return Result{}, err
	}
	defer func() {
		_ = childOut.Close()
		_ = childErr.Close()
	}()
	captured := new(capture)
	var streamed *streamWriter
	var stdoutWriter io.Writer = captureWriter{capture: captured, standard: true}
	if stdout != nil {
		streamed = &streamWriter{writer: stdout, cancel: cancel}
		stdoutWriter = streamed
	}
	var copies sync.WaitGroup
	var stdoutErr, stderrErr error
	copies.Go(func() {
		_, stdoutErr = io.Copy(stdoutWriter, childOut)
	})
	copies.Go(func() {
		_, stderrErr = io.Copy(captureWriter{capture: captured}, childErr)
	})
	done := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-childCtx.Done():
			_ = syscall.Kill(-process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()
	state, err := process.Wait()
	copies.Wait()
	close(done)
	<-watcherDone
	result := Result{Stdout: captured.out.Bytes(), Output: captured.combined.Bytes()}
	if streamed != nil && streamed.err != nil {
		return result, streamed.err
	}
	if errCtx := ctx.Err(); errCtx != nil {
		return result, errCtx
	}
	if err != nil {
		return result, err
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok {
		return result, fmt.Errorf("unknown exit status: %s", state)
	}
	if status.Signaled() {
		result.ExitCode = 128 + int(status.Signal())
	} else {
		result.ExitCode = status.ExitStatus()
	}
	if result.ExitCode == 0 {
		if stdoutErr != nil {
			return result, stdoutErr
		}
		return result, stderrErr
	}
	return result, nil
}

func start(cmd Cmd) (*os.Process, *os.File, *os.File, error) {
	path, err := exec.LookPath(cmd.Path)
	if err != nil {
		return nil, nil, nil, err
	}
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = stdin.Close() }()
	stdout, stdoutChild, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = stdoutChild.Close() }()
	stderr, stderrChild, err := os.Pipe()
	if err != nil {
		_ = stdout.Close()
		return nil, nil, nil, err
	}
	defer func() { _ = stderrChild.Close() }()
	// StartProcess preserves the environment entries, including repeated keys.
	process, err := os.StartProcess(path, append([]string{cmd.Path}, cmd.Args...), &os.ProcAttr{
		Dir:   cmd.Dir,
		Env:   cmd.Env,
		Files: []*os.File{stdin, stdoutChild, stderrChild},
		Sys:   &syscall.SysProcAttr{Setpgid: true},
	})
	if err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, nil, nil, err
	}
	return process, stdout, stderr, nil
}
