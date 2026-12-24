// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"cmp"
	"context"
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
	// maxRead bounds what one look reads of all files that it does not know yet, the smallest first. For those
	// beyond it size and time stand, too.
	maxRead = 256 << 20
	// settled is how old the last change of a file must be, so that the next one cannot have the same time.
	settled = 2 * time.Second
)

// errTooMany is the end of a walk over more files than are allowed.
var errTooMany = errors.New("too many files")

// Fingerprinter remembers the files of its last fingerprint, and reads only those again that changed since. Compare
// only fingerprints of the same one: what stands for a file depends on what it has read before. The zero value is
// ready. It is not safe for concurrent use.
type Fingerprinter struct {
	files map[string]printed
	read  int // files read by the last call

	// Tests set these.
	now      func() time.Time
	maxFiles int
	maxRead  int64
}

// printed is a file as it was when it was hashed.
type printed struct {
	stamp
	hash string
	// young files are read again: they changed so shortly before that another change may not show in the stamp.
	young bool
}

// stamp changes with the content of a file.
type stamp struct {
	dev, inode   uint64
	size         int64
	mtime, ctime int64
}

// unread is what stands for a file that is not read.
func (s stamp) unread() string { return hashOf(fmt.Sprintf("size %d time %d", s.size, s.mtime)) }

// toRead is a file that a look has to read.
type toRead struct {
	name string
	size int64
	// again is set for a young one. It stays within what the look before has read, and is read in any case:
	// else its fingerprint would change without the file.
	again bool
}

// Fingerprint returns the sha256 of every file below dir by its relative path, without those of git. It does not
// follow symbolic links, the hash of one is that of its target path. A file or directory that cannot be read has a
// hash that says so. If ctx ends, that is an error, and the next call goes on with what was read.
func (f *Fingerprinter) Fingerprint(ctx context.Context, dir string) (map[string]string, error) {
	limit, budget, now := f.maxFiles, f.maxRead, time.Now
	if limit <= 0 {
		limit = maxFingerprinted
	}
	if budget <= 0 {
		budget = maxRead
	}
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
	var list []toRead
	n := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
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
			fi, err := root.Lstat(name)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				out[name] = hashOf("unreadable")
				break
			}
			known, have := f.files[name]
			have = have && known.stamp == stampOf(fi)
			if have && !known.young {
				out[name], files[name] = known.hash, known
				break
			}
			list = append(list, toRead{name: name, size: fi.Size(), again: have})
		default:
			return nil
		}
		if n++; n > limit {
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
	slices.SortFunc(list, func(a, b toRead) int {
		if a.again != b.again {
			if a.again {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.size, b.size), cmp.Compare(a.name, b.name))
	})
	settledAt := now().Add(-settled).UnixNano()
	for _, r := range list {
		budget -= r.size
		p, ok := f.print(ctx, root, r.name, r.again || budget >= 0)
		if ctx.Err() != nil {
			f.remember(files)
			return nil, fmt.Errorf("site: %w", ctx.Err())
		}
		if !ok {
			continue
		}
		if out[r.name] = p.hash; p.stamp != (stamp{}) {
			p.young = p.hash != p.unread() && p.ctime >= settledAt
			files[r.name] = p
		}
	}
	f.files = files
	return out, nil
}

// remember adds the files of a look that was not finished.
func (f *Fingerprinter) remember(files map[string]printed) {
	if f.files == nil {
		f.files = map[string]printed{}
	}
	maps.Copy(f.files, files)
}

// print hashes a file, or only its size and time without read. ok is false for one that is gone. One without a
// stamp is not to be remembered.
func (f *Fingerprinter) print(ctx context.Context, root *os.Root, name string, read bool) (p printed, ok bool) {
	unreadable := printed{hash: hashOf("unreadable")}
	// It may have been replaced since: neither follow a link nor wait for a FIFO.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return printed{}, false
	}
	if err != nil {
		return unreadable, true
	}
	defer func() { _ = file.Close() }() // only read from
	fi, err := file.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return unreadable, true
	}
	p.stamp = stampOf(fi) // before it is read, so that no change is lost
	if !read || fi.Size() > maxHashed {
		p.hash = p.unread()
		return p, true
	}
	f.read++
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(whileWanted{ctx, file}, maxHashed)); err != nil {
		return unreadable, true
	}
	p.hash = hex.EncodeToString(h.Sum(nil))
	return p, true
}

// whileWanted is a reader that ends with ctx.
type whileWanted struct {
	ctx context.Context
	r   io.Reader
}

func (w whileWanted) Read(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.r.Read(b)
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
