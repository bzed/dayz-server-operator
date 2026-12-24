// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"syscall"
	"time"
)

const (
	// maxFingerprinted is how many files a site may have for a fingerprint.
	maxFingerprinted = 50_000
	// maxHashed is the size above which a file is not read: its size and time stand for the content.
	maxHashed = 64 << 20
	// settled is how old the last change of a file must be, so that the next one cannot have the same time.
	settled = 2 * time.Second
)

// errTooMany is the end of a walk over more files than are allowed.
var errTooMany = errors.New("too many files")

// Fingerprint returns the sha256 of every file below dir by its relative path, without those of git. It does
// not follow symbolic links, the hash of one is that of its target path. A file or directory that cannot be read
// has a hash that says so.
func Fingerprint(dir string) (map[string]string, error) { return new(Fingerprinter).Fingerprint(dir) }

// Fingerprinter remembers the files of its last fingerprint, and reads only those again that changed since. It
// is not safe for concurrent use.
type Fingerprinter struct {
	files map[string]printed
	read  int // files read by the last call

	// Tests set these.
	now      func() time.Time
	maxFiles int
}

// printed is a file as it was when it was hashed.
type printed struct {
	stamp
	hash string
}

// stamp changes with the content of a file.
type stamp struct {
	dev, inode   uint64
	size         int64
	mtime, ctime int64
}

// Fingerprint is the function of the same name.
func (f *Fingerprinter) Fingerprint(dir string) (map[string]string, error) {
	limit := f.maxFiles
	if limit <= 0 {
		limit = maxFingerprinted
	}
	now := time.Now
	if f.now != nil {
		now = f.now
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("site: %w", err)
	}
	defer func() { _ = root.Close() }() // only read from
	f.read = 0
	out, files := map[string]string{}, map[string]printed{}
	young := now().Add(-settled).UnixNano()
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && name != ".": // gone since its directory was read
			return nil
		case err != nil && name == ".":
			return err
		case d.Name() == ".git": // a file in a worktree
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case err != nil:
			out[name] = hashOf("unreadable")
		case d.Type()&fs.ModeSymlink != 0:
			target, err := root.Readlink(name)
			if err != nil {
				return nil //nolint:nilerr // gone, or no link any more: the next look sees it
			}
			out[name] = hashOf("link " + target)
		case d.Type().IsRegular():
			p, ok := f.print(root, name)
			if !ok {
				return nil
			}
			if out[name] = p.hash; p.stamp != (stamp{}) && p.ctime < young {
				files[name] = p
			}
		}
		if len(out) > limit {
			return errTooMany
		}
		return nil
	})
	if errors.Is(err, errTooMany) {
		return nil, fmt.Errorf("site: there are more than %d files below %s", limit, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("site: %w", err)
	}
	f.files = files
	return out, nil
}

// print hashes a file, if it is not the one that is known. ok is false for one that is gone. One without a stamp
// is not to be remembered.
func (f *Fingerprinter) print(root *os.Root, name string) (p printed, ok bool) {
	unreadable := printed{hash: hashOf("unreadable")}
	fi, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return printed{}, false
	}
	if err != nil {
		return unreadable, true
	}
	if known, have := f.files[name]; have && known.stamp == stampOf(fi) {
		return known, true
	}
	// It may have been replaced since: neither follow a link nor wait for a FIFO.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return printed{}, false
	}
	if err != nil {
		return unreadable, true
	}
	defer func() { _ = file.Close() }() // only read from
	if fi, err = file.Stat(); err != nil || !fi.Mode().IsRegular() {
		return unreadable, true
	}
	p.stamp = stampOf(fi) // before it is read, so that no change is lost
	if fi.Size() > maxHashed {
		p.hash = hashOf(fmt.Sprintf("size %d time %d", p.size, p.mtime))
		return p, true
	}
	f.read++
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(file, maxHashed)); err != nil {
		return unreadable, true
	}
	p.hash = hex.EncodeToString(h.Sum(nil))
	return p, true
}

func stampOf(fi fs.FileInfo) stamp {
	s := stamp{size: fi.Size(), mtime: fi.ModTime().UnixNano()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.dev, s.inode, s.ctime = uint64(st.Dev), st.Ino, time.Unix(st.Ctim.Unix()).UnixNano() //nolint:unconvert // the type of Dev depends on the platform
	}
	return s
}

func hashOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Diff lists the files, sorted, that are not the same in two fingerprints, also those that only one has.
func Diff(was, now map[string]string) []string {
	changed := map[string]bool{}
	for name, hash := range now {
		if old, had := was[name]; !had || old != hash {
			changed[name] = true
		}
	}
	for name := range was {
		if _, has := now[name]; !has {
			changed[name] = true
		}
	}
	return slices.Sorted(maps.Keys(changed))
}
