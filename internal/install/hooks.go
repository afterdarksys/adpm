package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type packageHook struct {
	file, runtime string
	args          []string
}

func (o Options) makeStage(db string) (string, error) {
	parent := ""
	if o.Chroot {
		if err := checkChroot(); err != nil {
			return "", err
		}
		parent = db
		if err := os.MkdirAll(parent, 0700); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(parent, "adpm-stage-")
}

func (o Options) hookRuntime(name string) (string, error) {
	if !o.Chroot {
		return exec.LookPath(name)
	}
	_, root, err := o.paths()
	if err != nil {
		return "", err
	}
	for _, dir := range []string{"usr/bin", "bin", "usr/local/bin"} {
		path := filepath.Join(root, dir, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return "/" + filepath.ToSlash(filepath.Join(dir, name)), nil
		}
	}
	return "", fmt.Errorf("%s unavailable in target root", name)
}

func (o Options) selectHook(root, phase string) (packageHook, error) {
	present := false
	for _, candidate := range []struct {
		ext, runtime string
		args         []string
	}{
		{".sash", "sash", []string{"--local"}}, {".sh", "bash", nil}, {".py", "python3", nil},
	} {
		file := phase + candidate.ext
		info, err := os.Lstat(filepath.Join(root, file))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return packageHook{}, err
		}
		if !info.Mode().IsRegular() {
			return packageHook{}, fmt.Errorf("%s must be a regular file", file)
		}
		present = true
		runtime, err := o.hookRuntime(candidate.runtime)
		if err != nil {
			continue
		}
		return packageHook{file, runtime, candidate.args}, nil
	}
	if present {
		return packageHook{}, fmt.Errorf("%s has no available runtime (tried sash, bash, python3 for packaged alternatives)", phase)
	}
	if phase == "POSTINSTALL" {
		info, err := os.Lstat(filepath.Join(root, "INSTALL.sh"))
		if os.IsNotExist(err) {
			return packageHook{}, nil
		}
		if err != nil {
			return packageHook{}, err
		}
		if !info.Mode().IsRegular() {
			return packageHook{}, fmt.Errorf("INSTALL.sh must be a regular file")
		}
		runtime, err := o.hookRuntime("bash")
		if err != nil {
			return packageHook{}, err
		}
		return packageHook{"INSTALL.sh", runtime, nil}, nil
	}
	return packageHook{}, nil
}

func (o Options) validateHooks(root string) error {
	for _, phase := range []string{"PREINSTALL", "POSTINSTALL"} {
		for _, ext := range []string{".sash", ".sh", ".py"} {
			info, err := os.Lstat(filepath.Join(root, phase+ext))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s must be a regular file", phase+ext)
			}
		}
		if _, err := o.selectHook(root, phase); err != nil {
			return err
		}
	}
	return nil
}

func (o Options) runHook(root, requested, db, prefix, platform, name, version, action string) error {
	phase := strings.TrimSuffix(requested, ".sh")
	hook, err := o.selectHook(root, phase)
	if err != nil {
		return err
	}
	if hook.file == "" {
		return nil
	}
	prefix, err = filepath.Abs(prefix)
	if err != nil {
		return err
	}
	db, err = filepath.Abs(db)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	target := ""
	if o.Root != "" {
		_, target, err = o.paths()
		if err != nil {
			return err
		}
	}
	script := filepath.Join(root, hook.file)
	cwd := root
	if o.Chroot {
		rel, err := inside(target, root)
		if err != nil {
			return err
		}
		root = "/" + filepath.ToSlash(rel)
		cwd = root
		script = filepath.Join(root, hook.file)
		rel, err = inside(target, db)
		if err != nil {
			return err
		}
		db = "/" + filepath.ToSlash(rel)
		prefix = "/"
	}
	cmd := exec.Command(hook.runtime, append(hook.args, script)...)
	cmd.Dir = cwd
	if o.Chroot {
		if err := configureChroot(cmd, target); err != nil {
			return err
		}
		target = "/"
	}
	cmd.Env = append(os.Environ(), "ADPM_PREFIX="+prefix, "ADPM_DB="+db, "ADPM_ROOT="+target,
		"ADPM_PACKAGE_ROOT="+root, "ADPM_PACKAGE_NAME="+name, "ADPM_PACKAGE_VERSION="+version,
		"PACKAGE_NAME="+name, "PACKAGE_VERSION="+version, "ADPM_PLATFORM="+platform,
		"ADPM_ACTION="+action, "ADPM_HOOK="+strings.ToLower(phase))
	cmd.Stdout = o.out()
	cmd.Stderr = o.errOut()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("package %s hook %s failed: %w", name, hook.file, err)
	}
	return nil
}
