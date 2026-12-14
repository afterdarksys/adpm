package nativesync

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// AcceptConfig explicitly accepts a previously observed vendor companion. Keep the live
// inode (and thus ownership, ACLs and SELinux labels); save a private backup
// first. This is not a three-way merge. The vendor file is retained for review.
func AcceptConfig(ctx context.Context, db, path string, runner Runner, backend Backend) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("use an absolute, clean configuration path")
	}
	snapshot, err := Load(db, backend)
	if err != nil {
		return "", err
	}
	if snapshot.Source != backend.Source {
		return "", fmt.Errorf("native database source differs from snapshot")
	}
	var selected *Config
	for i := range snapshot.Configs {
		c := &snapshot.Configs[i]
		if c.Path == path && !c.Orphaned {
			if selected != nil {
				return "", fmt.Errorf("configuration has multiple native owners; resolve manually")
			}
			selected = c
		}
	}
	newDigest := ""
	if selected != nil {
		newDigest = selected.RPMNew
		if backend.Companions == PacmanCompanions {
			newDigest = selected.PacNew
		}
	}
	if selected == nil || selected.SHA256 == "" || newDigest == "" || selected.Error != "" {
		return "", fmt.Errorf("no readable current file and vendor companion in snapshot; run native sync and review first")
	}
	if runner == nil {
		runner = Run
	}
	_, configs, _, err := backend.Read(ctx, runner)
	if err != nil {
		return "", err
	}
	owners := 0
	for _, c := range configs {
		if c.Path != path {
			continue
		}
		owners++
		if c.Package != selected.Package || c.Digest != selected.Digest || c.Algorithm != selected.Algorithm {
			return "", fmt.Errorf("native ownership changed; sync and review again")
		}
	}
	if owners != 1 {
		return "", fmt.Errorf("native ownership changed; sync and review again")
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer dir.Close()
	name := filepath.Base(path)
	f, err := dir.OpenFile(name, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || stat.Nlink != 1 {
		return "", fmt.Errorf("configuration must be a regular file with one hard link")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	before, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil {
		return "", err
	}
	vendor, err := dir.OpenFile(name+backend.Companions.New, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	vinfo, err := vendor.Stat()
	if err != nil {
		vendor.Close()
		return "", err
	}
	if !vinfo.Mode().IsRegular() {
		vendor.Close()
		return "", fmt.Errorf("vendor companion is not a regular file")
	}
	after, err := io.ReadAll(io.LimitReader(vendor, (16<<20)+1))
	vendor.Close()
	if err != nil {
		return "", err
	}
	if sha(before) != selected.SHA256 || sha(after) != newDigest {
		return "", fmt.Errorf("configuration or vendor companion changed since snapshot; sync and review again")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	backup := fmt.Sprintf("%s.adpm-backup-%x", name, token)
	b, err := dir.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	backupPath := filepath.Join(filepath.Dir(path), backup)
	if _, err := b.Write(before); err != nil {
		b.Close()
		return backupPath, err
	}
	if err := b.Sync(); err != nil {
		b.Close()
		return backupPath, err
	}
	if err := b.Close(); err != nil {
		return backupPath, err
	}
	// Recheck path identity after preparing the backup. Other tools do not
	// necessarily honor advisory locks; administrators should stop concurrent edits.
	latest, err := dir.Lstat(name)
	if err != nil {
		return backupPath, err
	}
	if !os.SameFile(info, latest) {
		return backupPath, fmt.Errorf("configuration replaced during apply")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return backupPath, err
	}
	current, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil {
		return backupPath, err
	}
	if sha(current) != selected.SHA256 {
		return backupPath, fmt.Errorf("configuration edited during apply")
	}
	replace := func(content []byte) error {
		if _, err := f.WriteAt(content, 0); err != nil {
			return err
		}
		if err := f.Truncate(int64(len(content))); err != nil {
			return err
		}
		return f.Sync()
	}
	if err := replace(after); err != nil {
		if restoreErr := replace(before); restoreErr != nil {
			return backupPath, fmt.Errorf("apply failed: %v; restore failed: %v; backup: %s", err, restoreErr, backupPath)
		}
		return backupPath, fmt.Errorf("apply failed, original restored: %w", err)
	}
	return backupPath, nil
}
