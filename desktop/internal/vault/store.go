package vault

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Store is the folder of backup files ($XDG_DATA_HOME/kumokeep/vault-backups,
// 0700), one file per backup, named by its time:
// vault-20261206T101500Z.json.
type Store struct{ Dir string }

const (
	filePrefix = "vault-"
	fileSuffix = ".json"
	fileTime   = "20060102T150405Z"
	// KeepDaily: one backup per day is kept for this long…
	KeepDaily = 30 * 24 * time.Hour
	// KeepMonthly: …and one per month, for this many months.
	KeepMonthly = 12
)

// File is a stored backup.
type File struct {
	Path string    `json:"path"`
	Time time.Time `json:"time"`
	Size int64     `json:"size"`
}

// Save writes a backup (0600, atomically) and returns its file.
func (s Store) Save(data []byte, at time.Time) (File, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return File{}, err
	}
	os.Chmod(s.Dir, 0o700)
	at = at.UTC().Truncate(time.Second)
	name := filepath.Join(s.Dir, filePrefix+at.Format(fileTime)+fileSuffix)
	tmp, err := os.CreateTemp(s.Dir, ".vault-*.tmp")
	if err != nil {
		return File{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return File{}, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return File{}, err
	}
	if err := tmp.Close(); err != nil {
		return File{}, err
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		return File{}, err
	}
	return File{Path: name, Time: at, Size: int64(len(data))}, nil
}

// List returns the backups, newest first.
func (s Store) List() ([]File, error) {
	entries, err := os.ReadDir(s.Dir)
	if os.IsNotExist(err) {
		return []File{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, filePrefix) || !strings.HasSuffix(name, fileSuffix) {
			continue
		}
		t, err := time.Parse(fileTime, strings.TrimSuffix(strings.TrimPrefix(name, filePrefix), fileSuffix))
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{Path: filepath.Join(s.Dir, name), Time: t, Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// Prune deletes backups beyond the retention: within KeepDaily the newest
// of each day, then the newest of each month for KeepMonthly months. The
// newest backup always stays.
func (s Store) Prune(now time.Time) ([]File, error) {
	files, err := s.List()
	if err != nil {
		return nil, err
	}
	var removed []File
	for _, f := range expired(files, now) {
		if err := os.Remove(f.Path); err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		removed = append(removed, f)
	}
	return removed, nil
}

// expired picks the files Prune removes; files are newest first.
func expired(files []File, now time.Time) []File {
	var out []File
	days, months := map[string]bool{}, map[string]bool{}
	oldestMonth := now.UTC().AddDate(0, -KeepMonthly, 0)
	for i, f := range files {
		t := f.Time.UTC()
		day, month := t.Format("2006-01-02"), t.Format("2006-01")
		keep := i == 0
		switch {
		case now.Sub(t) <= KeepDaily:
			keep = keep || !days[day]
		case t.After(oldestMonth):
			keep = keep || !months[month]
		}
		days[day], months[month] = true, true
		if !keep {
			out = append(out, f)
		}
	}
	return out
}
