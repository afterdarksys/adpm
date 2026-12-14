package install

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/afterdarksys/adpm/internal/scan"
	"github.com/afterdarksys/adpm/internal/security"
)

func (o *Options) loadPolicy() error {
	p, err := security.LoadSystem()
	if err != nil {
		return err
	}
	o.policy = p
	return nil
}
func (o Options) checkSecurityTree(root string) error {
	if o.policy.DenyHooks {
		names := []string{"INSTALL.sh"}
		for _, phase := range []string{"PREINSTALL", "POSTINSTALL"} {
			for _, ext := range []string{".sh", ".py", ".sash"} {
				names = append(names, phase+ext)
			}
		}
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
				return fmt.Errorf("security policy denies hook %s", name)
			} else if !os.IsNotExist(err) {
				return err
			}
		}
	}
	if o.policy.DenyHooks || o.policy.RequireScan {
		wheels, err := filepath.Glob(filepath.Join(root, "python", "*.whl"))
		if err != nil {
			return err
		}
		if len(wheels) > 0 {
			return fmt.Errorf("security policy requires Python files staged in payload; pip effects are not covered")
		}
	}
	if o.policy.RequireScan {
		if err := security.RootOwned(o.policy.Scanner); err != nil {
			return err
		}
		report, err := scan.Tree(o.Context, root, o.policy.Scanner, o.Offline, o.errOut())
		if err != nil {
			return err
		}
		if report.Status != "passed" {
			return fmt.Errorf("security policy blocked scan: %s (%d vulnerabilities)", report.Status, report.Vulnerabilities)
		}
	}
	return nil
}
