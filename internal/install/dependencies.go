package install

import (
	"fmt"

	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/state"
)

func installedPackages(db string) ([]resolve.Package, error) {
	records, err := state.ListInstalled(db)
	if err != nil {
		return nil, err
	}
	var packages []resolve.Package
	for _, record := range records {
		p, err := resolve.FromMetadata(record)
		if err != nil {
			return nil, fmt.Errorf("installed metadata: %w", err)
		}
		p.Installed = true
		packages = append(packages, p)
	}
	return packages, nil
}

func checkSystemChange(db, name string, replacement map[string]any) error {
	packages, err := installedPackages(db)
	if err != nil {
		return err
	}
	next := make([]resolve.Package, 0, len(packages)+1)
	for _, p := range packages {
		if p.Name != name {
			next = append(next, p)
		}
	}
	if replacement != nil {
		p, err := resolve.FromMetadata(replacement)
		if err != nil {
			return err
		}
		next = append(next, p)
	}
	return resolve.Validate(next)
}
