// Package logging writes structured command events independently of package state.
package logging

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/afterdarksys/adpm/internal/permissions"
)

type Logger struct {
	path, level, command, id string
	started                  time.Time
}

type Event struct {
	Timestamp    string `json:"timestamp"`
	Level        string `json:"level"`
	Event        string `json:"event"`
	Command      string `json:"command"`
	InvocationID string `json:"invocation_id"`
	PID          int    `json:"pid"`
	UID          int    `json:"uid"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	DurationMS   *int64 `json:"duration_ms,omitempty"`
}

// New checks the destination even when info events are filtered out. Each event
// reopens the file so external rename/create rotation works for long commands.
func New(path, level, command string) (*Logger, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("logging.file must be an absolute path")
	}
	if level != "info" && level != "error" {
		return nil, fmt.Errorf("logging.level must be info or error")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, err
	}
	if err := permissions.TrustedDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	l := &Logger{path: path, level: level, command: command, started: time.Now()}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	l.id = hex.EncodeToString(id[:])
	f, err := l.open()
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Logger) open() (*os.File, error) {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0640)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		uid, _, links, idErr := permissions.IDs(info)
		if idErr != nil {
			err = idErr
		} else if !info.Mode().IsRegular() || links != 1 || (uid != 0 && uid != uint32(os.Geteuid())) || info.Mode().Perm()&0022 != 0 {
			err = fmt.Errorf("log must be a regular, singly linked file owned by root or the current user and not writable by group/others")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (l *Logger) Start() error { return l.write("command_started", "info", nil) }
func (l *Logger) Finish(code int) error {
	level := "info"
	if code != 0 {
		level = "error"
	}
	return l.write("command_finished", level, &code)
}

func (l *Logger) write(kind, level string, code *int) error {
	if l.level == "error" && level != "error" {
		return nil
	}
	event := Event{Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Level: level, Event: kind, Command: l.command, InvocationID: l.id, PID: os.Getpid(), UID: os.Geteuid(), ExitCode: code}
	if code != nil {
		elapsed := time.Since(l.started).Milliseconds()
		event.DurationMS = &elapsed
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if err := permissions.TrustedDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	f, err := l.open()
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}
