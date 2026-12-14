package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/afterdarksys/adpm/internal/permissions"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxConfigSize = 1 << 20

type configBaseline struct {
	Vendor  []byte `json:"vendor"`
	Pending bool   `json:"pending,omitempty"`
}
type configChange struct {
	Data     []byte
	Mode     os.FileMode
	Incoming []byte
	Conflict bool
	UID, GID *uint32
}
type configPlan struct {
	Changes   map[string]configChange
	Baselines map[string]configBaseline
	Sidecars  []string
}

func configBaselines(record map[string]any) (map[string]configBaseline, error) {
	result := map[string]configBaseline{}
	if record["config_baselines"] == nil {
		return result, nil
	}
	data, err := json.Marshal(record["config_baselines"])
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("invalid configuration baseline: %w", err)
	}
	return result, nil
}
func readConfig(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxConfigSize {
		return nil, 0, fmt.Errorf("config must be a regular file of at most 1 MiB: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxConfigSize {
		return nil, 0, fmt.Errorf("config exceeds 1 MiB")
	}
	return data, info.Mode().Perm(), nil
}
func (o Options) prepareConfigs(root, prefix, platform string, meta, current map[string]any) (*configPlan, error) {
	plan := &configPlan{Changes: map[string]configChange{}, Baselines: map[string]configBaseline{}}
	names, err := stringList(meta["config_files"])
	if err != nil {
		return nil, err
	}
	if len(names) > 64 {
		return nil, fmt.Errorf("at most 64 config files per package")
	}
	old, err := configBaselines(current)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if name == "" || filepath.IsAbs(name) || filepath.Clean(name) != name || strings.Contains(name, "\\") || escapes(name) {
			return nil, fmt.Errorf("invalid config path %q", name)
		}
		source, err := safeJoin(filepath.Join(root, "payload", platform), name)
		if err != nil {
			return nil, err
		}
		incoming, mode, err := readConfig(source)
		if err != nil {
			return nil, err
		}
		mapped, err := o.mapPayload(name)
		if err != nil {
			return nil, err
		}
		dest, err := safeJoin(prefix, mapped)
		if err != nil {
			return nil, err
		}
		if _, ok := plan.Changes[dest]; ok {
			return nil, fmt.Errorf("duplicate config path %s", name)
		}
		change := configChange{Data: incoming, Mode: mode, Incoming: incoming}
		local, localMode, err := readConfig(dest)
		if err == nil {
			change.Mode = localMode
			info, e := os.Lstat(dest)
			if e != nil {
				return nil, e
			}
			uid, gid, _, e := permissions.IDs(info)
			if e != nil {
				return nil, e
			}
			change.UID, change.GID = &uid, &gid
			if baseline, ok := old[mapped]; ok && (!baseline.Pending || bytes.Equal(local, baseline.Vendor)) {
				change.Data, change.Conflict = mergeConfig(baseline.Vendor, local, incoming)
			} else if !bytes.Equal(local, incoming) {
				change.Data = local
				change.Conflict = true
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if change.Conflict {
			side := dest + ".adpmnew"
			if _, err := safeJoin(prefix, mapped+".adpmnew"); err != nil {
				return nil, err
			}
			if _, err := os.Lstat(side); err == nil {
				return nil, fmt.Errorf("review existing config proposal before upgrading: %s", side)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
			plan.Sidecars = append(plan.Sidecars, side)
		}
		plan.Changes[dest] = change
		plan.Baselines[mapped] = configBaseline{Vendor: incoming, Pending: change.Conflict}
	}
	for rel := range old {
		dest, err := safeJoin(prefix, rel)
		if err != nil {
			return nil, err
		}
		if _, declared := plan.Changes[dest]; declared {
			continue
		}
		keep, err := preserveModifiedConfig(current, dest)
		if err != nil {
			return nil, err
		}
		if !keep {
			continue
		}
		// A removed declaration must never turn a local config into replaceable data.
		incoming := filepath.Join(root, "payload", platform, rel)
		if _, err := os.Lstat(incoming); err == nil {
			return nil, fmt.Errorf("cannot overwrite modified former config %s", dest)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return plan, nil
}

// Merge conservative, contiguous edit ranges. Overlaps and binary edits retain
// local bytes and produce a separate vendor proposal, never conflict markers.
func mergeConfig(base, local, incoming []byte) ([]byte, bool) {
	if bytes.Equal(local, base) {
		return incoming, false
	}
	if bytes.Equal(incoming, base) || bytes.Equal(local, incoming) {
		return local, false
	}
	if bytes.IndexByte(base, 0) >= 0 || bytes.IndexByte(local, 0) >= 0 || bytes.IndexByte(incoming, 0) >= 0 {
		return local, true
	}
	b := strings.SplitAfter(string(base), "\n")
	l := strings.SplitAfter(string(local), "\n")
	n := strings.SplitAfter(string(incoming), "\n")
	type edit struct {
		start, end int
		lines      []string
	}
	diff := func(x []string) edit {
		a, z := 0, 0
		for a < len(b) && a < len(x) && b[a] == x[a] {
			a++
		}
		for z < len(b)-a && z < len(x)-a && b[len(b)-1-z] == x[len(x)-1-z] {
			z++
		}
		return edit{a, len(b) - z, x[a : len(x)-z]}
	}
	x, y := diff(l), diff(n)
	if x.start > y.start {
		x, y = y, x
	}
	if x.end > y.start || x.start == y.start {
		return local, true
	}
	result := append([]string{}, b[:x.start]...)
	result = append(result, x.lines...)
	result = append(result, b[x.end:y.start]...)
	result = append(result, y.lines...)
	result = append(result, b[y.end:]...)
	return []byte(strings.Join(result, "")), false
}
func (o Options) applyConfigs() error {
	if o.configs == nil {
		return nil
	}
	for dest, c := range o.configs.Changes {
		if err := writeConfig(dest, c.Data, c.Mode, c.UID, c.GID); err != nil {
			return err
		}
		if c.Conflict {
			if err := writeConfig(dest+".adpmnew", c.Incoming, c.Mode, nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(o.errOut(), "config conflict: retained %s; review %s.adpmnew\n", dest, dest)
		}
	}
	return nil
}
func writeConfig(path string, data []byte, mode os.FileMode, uid, gid *uint32) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".adpm-config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		if uid != nil && gid != nil {
			err = f.Chown(int(*uid), int(*gid))
		}
		if err == nil {
			err = f.Chmod(mode)
		}
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func preserveModifiedConfig(record map[string]any, path string) (bool, error) {
	baselines, err := configBaselines(record)
	if err != nil {
		return false, err
	}
	if len(baselines) == 0 {
		return false, nil
	}
	prefix, _ := record["prefix"].(string)
	rel, err := filepath.Rel(prefix, path)
	if err != nil {
		return false, err
	}
	baseline, ok := baselines[rel]
	if !ok {
		return false, nil
	}
	local, _, err := readConfig(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !bytes.Equal(local, baseline.Vendor), nil
}

// Declared config content can legitimately differ from the initial install.
// Refresh only those entries in a snapshot, never unrelated executable baselines.
func configSnapshotRecord(record map[string]any) (map[string]any, error) {
	baselines, err := configBaselines(record)
	if err != nil || len(baselines) == 0 {
		return record, err
	}
	prefix, _ := record["prefix"].(string)
	var manifest permissionManifest
	encoded, err := json.Marshal(record["permissions"])
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		return nil, err
	}
	var paths []string
	for rel := range baselines {
		path, err := safeJoin(prefix, rel)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	fresh, err := capturePermissions(prefix, paths)
	if err != nil {
		return nil, err
	}
	if manifest.Files == nil {
		manifest.Files = map[string]permissionEntry{}
	}
	for rel, entry := range fresh.Files {
		manifest.Files[rel] = entry
	}
	copy := map[string]any{}
	for key, val := range record {
		copy[key] = val
	}
	copy["permissions"] = manifest
	return copy, nil
}
