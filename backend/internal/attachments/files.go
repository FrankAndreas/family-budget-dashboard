package attachments

// The receipt files on disk, in ATTACHMENTS_DIR: each under its attachment id, never under the uploaded name; the
// inbox's waiting mails and photos in its folder "inbox", under their entry's id. Nothing outside the folder is ever
// read, written or removed.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// inboxFolder holds the files of the receipt inbox. The sweeps of attachments never delete it or anything in it.
const inboxFolder = "inbox"

// orphanAfter: a file is written a moment before its row is committed, so one without a row is only an orphan after this.
const orphanAfter = time.Hour

// Files are the files of the folder Dir.
type Files struct{ Dir string }

// Inbox is the folder of the receipt inbox's waiting mails and photos.
func (f Files) Inbox() Files { return Files{Dir: filepath.Join(f.Dir, inboxFolder)} }

// Read is the content of the file of an id.
func (f Files) Read(id string) (data []byte, err error) {
	file, err := f.Open(id)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

// path is the file of an attachment's id: a plain name, no path.
func (f Files) path(id string) (string, error) {
	if f.Dir == "" || !filepath.IsLocal(id) || id == "." || filepath.Base(id) != id {
		return "", fmt.Errorf("attachments: %q is no file of the receipt folder", id)
	}
	return filepath.Join(f.Dir, id), nil
}

// Write stores the file of an id, and it is on the disk when Write returns: the paper may be thrown away. The modes are
// Python's (before the umask). A file that can't be written whole is removed.
func (f Files) Write(id string, data []byte) (err error) {
	path, err := f.path(id)
	if err != nil {
		return err
	}
	if err := makeFolder(f.Dir); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	// And its name in the folder, which the file's sync does not promise
	return syncFolder(f.Dir)
}

// makeFolder makes the folder where it isn't there yet, and its name is on the disk, too: a file in it is only kept if
// the folder is.
func makeFolder(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(dir))
}

func syncFolder(dir string) error {
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

// Open opens the file of an id; only a regular file.
func (f Files) Open(id string) (*os.File, error) {
	path, err := f.path(id)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("attachments: %s is no file", path)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// Remove deletes files by their names in the folder: an id, or what Link returns ("inbox/<id>"). One already gone is
// no error.
func (f Files) Remove(names ...string) error {
	var failed []error
	for _, name := range names {
		if f.Dir == "" || !filepath.IsLocal(name) || filepath.Clean(name) == "." {
			failed = append(failed, fmt.Errorf("attachments: %q is no file of the receipt folder", name))
			continue
		}
		if err := os.Remove(filepath.Join(f.Dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// RemoveOrphans deletes the folder's files whose name is no known id, once they are older than an hour (by file time).
// Files older than the database (born: db.Born) can't be left over from it and stay: the database may be a new one, made
// because DATABASE_URL names the wrong file. Folders stay, with all that is in them. It returns how many were removed.
func RemoveOrphans(dir string, known map[string]bool, now, born time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := now.Add(-orphanAfter)
	removed, older := 0, 0
	for _, entry := range entries {
		if known[entry.Name()] || entry.Name() == inboxFolder {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Stat(path) // as Python's is_file: a link to a file counts
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if info.ModTime().Before(born) {
			older++
			continue
		}
		if err := os.Remove(path); err != nil {
			return removed, err
		}
		removed++
	}
	if older > 0 {
		slog.Warn("Receipt files the database doesn't know are older than the database and are kept: does DATABASE_URL "+
			"name the right file?", "files", older, "folder", dir, "database_made", born.Format(time.DateTime))
	}
	return removed, nil
}
