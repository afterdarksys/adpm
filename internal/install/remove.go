package install

import (
	"fmt"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/state"
	"path/filepath"
	"sort"
)

// Remove validates the final dependency set and removes all requested packages
// in one recoverable transaction. This also permits removal of a runtime cycle.
func (o Options) Remove(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("specify packages to remove")
	}
	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	if err := o.prepareTarget(db, prefix); err != nil {
		return err
	}
	if err := checkPending(db); err != nil {
		return err
	}
	records := map[string]map[string]any{}
	var paths []string
	for _, name := range names {
		if _, err := state.EnsureIdentity(name, "package"); err != nil {
			return err
		}
		if _, ok := records[name]; ok {
			continue
		}
		record, err := state.ReadInstalled(db, name)
		if err != nil {
			return err
		}
		if record == nil {
			return fmt.Errorf("package is not installed: %s", name)
		}
		if err := o.validateTargetRecord(prefix, record); err != nil {
			return err
		}
		records[name] = record
		files, err := stringList(record["files"])
		if err != nil {
			return err
		}
		paths = append(paths, files...)
		paths = append(paths, filepath.Join(db, "installed", name+".json"))
	}
	packages, err := installedPackages(db)
	if err != nil {
		return err
	}
	var remaining []resolve.Package
	for _, p := range packages {
		if _, removed := records[p.Name]; !removed {
			remaining = append(remaining, p)
		}
	}
	if err := resolve.Validate(remaining); err != nil {
		return err
	}
	var ordered []string
	for name := range records {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	return o.transaction(db, prefix, "remove-set", "1", nil, nil, func() error {
		for _, name := range ordered {
			if err := removeOwnedFiles(db, name, records[name], o.checkpointAt); err != nil {
				return err
			}
			if _, err := state.RecordRemove(db, name, nil); err != nil {
				return err
			}
			fmt.Fprintf(o.out(), "uninstalled %s\n", name)
		}
		return nil
	}, paths...)
}
