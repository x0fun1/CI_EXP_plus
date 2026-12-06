package service

import (
	"ci-trainer/internal/fileio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/uuid"
)

type storageEntry struct {
	name string
	info fs.FileInfo
}

type verifiedStorageEntry struct {
	source storageEntry
	target fs.FileInfo
	digest [sha256.Size]byte
}

// verifiedTreeCopy owns the new entries until the caller commits its config (or
// another reference to the new tree). The old files remain intact until cleanSource.
type verifiedTreeCopy struct {
	source, destination string
	src, dst, anchor    *os.Root
	srcID, dstID        fs.FileInfo
	created, parents    []storageEntry
	entries             []verifiedStorageEntry
	bytes               int64
	moveID              string
	resume              bool
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Resolve existing parents so a spelling or parent symlink cannot bypass the
// nesting checks. The chosen directory itself must not be a link.
func canonicalStorageDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("请选择绝对目录路径")
	}
	path = filepath.Clean(path)
	var suffix []string
	for {
		info, err := os.Lstat(path)
		if err == nil {
			if len(suffix) == 0 && info.Mode().Type() != fs.ModeDir {
				return "", fmt.Errorf("%q 不是可用的普通目录（不允许符号链接）", path)
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			if !isDirectory(resolved) {
				return "", fmt.Errorf("%q 不是可用的目录", resolved)
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || parent == path {
			return "", err
		}
		suffix = append(suffix, filepath.Base(path))
		path = parent
	}
}

func sameStorageDirectory(a, b string) bool {
	if rel, err := filepath.Rel(a, b); err == nil && rel == "." {
		return true
	}
	aInfo, aErr := os.Lstat(a)
	bInfo, bErr := os.Lstat(b)
	return aErr == nil && bErr == nil && aInfo.IsDir() && bInfo.IsDir() && os.SameFile(aInfo, bInfo)
}

func storageDirectoriesOverlap(a, b string) bool {
	return storageDirectoryContains(a, b) || storageDirectoryContains(b, a)
}

func storageDirectoryContains(parent, path string) bool {
	if rel, err := filepath.Rel(parent, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	// Compare existing ancestors by identity for case-insensitive volumes and aliases.
	for {
		if sameStorageDirectory(parent, path) {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

func walkStorageTree(ctx context.Context, root *os.Root, visit func(storageEntry) error) error {
	return fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil || name == "." {
			return err
		}
		rel, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		info, err := root.Lstat(rel)
		if err != nil {
			return err
		}
		return visit(storageEntry{name: rel, info: info})
	})
}

func addStorageSize(total *int64, size int64) error {
	if size < 0 || size > math.MaxInt64-*total {
		return errors.New("素材库大小超出可统计范围")
	}
	*total += size
	return nil
}

func storageDirectoryBytes(ctx context.Context, dir string) (int64, error) {
	root, _, err := openPlainStorageRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	var total int64
	if runtime.GOOS == "windows" {
		// Windows ReadDir already returns each entry's size. Its directory
		// handles are confined by root.FS(), and WalkDir does not follow links.
		err := fs.WalkDir(root.FS(), ".", func(_ string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil || !entry.Type().IsRegular() {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return addStorageSize(&total, info.Size())
		})
		return total, err
	}
	err = walkStorageTree(ctx, root, func(entry storageEntry) error {
		if entry.info.Mode().IsRegular() {
			return addStorageSize(&total, entry.info.Size())
		}
		return nil
	})
	return total, err
}

func openPlainStorageRoot(path string) (*os.Root, fs.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if before.Mode().Type() != fs.ModeDir {
		return nil, nil, fmt.Errorf("%q 不是可用的普通目录", path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := storageDirectoryID(root, ".")
	if err == nil && !os.SameFile(before, info) {
		err = fmt.Errorf("迁移期间目录 %q 发生变化", path)
	}
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, info, nil
}

// Take the identity from an open handle so it remains valid after a replacement
// at the old name, including on Windows where Lstat can retrieve the ID lazily.
func storageDirectoryID(root *os.Root, name string) (fs.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if before.Mode().Type() != fs.ModeDir {
		return nil, fmt.Errorf("%q 不是可用的普通目录", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err == nil && (info.Mode().Type() != fs.ModeDir || !os.SameFile(before, info)) {
		err = fmt.Errorf("迁移期间目录 %q 发生变化", name)
	}
	return info, err
}

// copyVerifiedTree does not delete any source entry. A failed copy rolls back
// only newly created entries. A successful copy must be closed by the caller.
func copyVerifiedTree(ctx context.Context, source, destination string) (*verifiedTreeCopy, error) {
	return copyVerifiedTreeForMove(ctx, source, destination, "", false)
}

func copyVerifiedTreeForMove(ctx context.Context, source, destination, moveID string, resume bool) (_ *verifiedTreeCopy, err error) {
	source, err = canonicalStorageDirectory(source)
	if err != nil {
		return nil, err
	}
	destination, err = canonicalStorageDirectory(destination)
	if err != nil {
		return nil, err
	}
	if storageDirectoriesOverlap(source, destination) {
		return nil, errors.New("新旧素材库目录不能相同或互相包含")
	}
	c := &verifiedTreeCopy{source: source, destination: destination, moveID: moveID, resume: resume}
	defer func() {
		if err != nil {
			err = migrationRollbackError(err, c.rollback())
			c.close()
		}
	}()
	c.src, c.srcID, err = openPlainStorageRoot(source)
	if err != nil {
		return nil, err
	}
	if err := walkStorageTree(ctx, c.src, func(entry storageEntry) error {
		if entry.info.IsDir() {
			info, err := storageDirectoryID(c.src, entry.name)
			if err != nil {
				return err
			}
			entry.info = info
		} else if !entry.info.Mode().IsRegular() {
			return fmt.Errorf("无法迁移 %q：素材库中不允许符号链接或特殊文件", entry.name)
		} else if err := addStorageSize(&c.bytes, entry.info.Size()); err != nil {
			return err
		}
		c.entries = append(c.entries, verifiedStorageEntry{source: entry})
		return nil
	}); err != nil {
		return nil, err
	}
	if err := c.openDestination(); err != nil {
		return nil, err
	}
	if err := c.probeDestination(); err != nil {
		return nil, fmt.Errorf("目标目录不可写: %w", err)
	}
	buffer := make([]byte, 256*1024)
	for i := range c.entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := &c.entries[i]
		if entry.source.info.IsDir() {
			entry.target, err = createStorageSubdir(c.dst, entry.source.name, &c.created, true)
		} else {
			err = c.copyFile(ctx, entry, buffer)
		}
		if err != nil {
			return nil, fmt.Errorf("复制 %q: %w", entry.source.name, err)
		}
	}
	// A journaled move revalidates under the library write gate immediately
	// before switching roots. Standalone copies still validate before return.
	if moveID == "" {
		if err := c.validate(ctx); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *verifiedTreeCopy) openDestination() error {
	ancestor := c.destination
	for {
		_, err := os.Lstat(ancestor)
		if !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			break
		}
		up := filepath.Dir(ancestor)
		if up == ancestor {
			return err
		}
		ancestor = up
	}
	if ancestor == c.destination {
		var err error
		c.dst, c.dstID, err = openPlainStorageRoot(c.destination)
		return err
	}
	anchor, _, err := openPlainStorageRoot(ancestor)
	if err != nil {
		return err
	}
	c.anchor = anchor
	rel, err := filepath.Rel(ancestor, c.destination)
	if err != nil {
		return err
	}
	current := ""
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		if _, err := createStorageSubdir(anchor, current, &c.parents, false); err != nil {
			return err
		}
	}
	c.dst, err = anchor.OpenRoot(rel)
	if err != nil {
		return err
	}
	c.dstID, err = storageDirectoryID(c.dst, ".")
	if err == nil && !os.SameFile(c.parents[len(c.parents)-1].info, c.dstID) {
		err = errors.New("迁移期间目标目录已被替换")
	}
	return err
}

func createStorageSubdir(root *os.Root, name string, created *[]storageEntry, allowExisting bool) (fs.FileInfo, error) {
	err := root.Mkdir(name, 0700)
	if err != nil {
		if allowExisting && errors.Is(err, fs.ErrExist) {
			return storageDirectoryID(root, name)
		}
		return nil, err
	}
	info, err := storageDirectoryID(root, name)
	*created = append(*created, storageEntry{name, info})
	return info, err
}

func (c *verifiedTreeCopy) probeDestination() error {
	name := ".ci-library-check-" + uuid.NewString()
	f, err := c.dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	c.created = append(c.created, storageEntry{name, info})
	err = errors.Join(statErr, f.Close())
	if err != nil {
		return err
	}
	if err := removeOwnedStorageEntry(c.dst, c.created[len(c.created)-1]); err != nil {
		return err
	}
	c.created = c.created[:len(c.created)-1]
	return nil
}

func sameStorageEntry(expected, found fs.FileInfo) bool {
	return expected != nil && found != nil && expected.Mode().Type() == found.Mode().Type() && os.SameFile(expected, found) &&
		(expected.IsDir() || (expected.Size() == found.Size() && expected.ModTime().Equal(found.ModTime())))
}

func openStorageRegular(root *os.Root, name string, expected fs.FileInfo) (*os.File, fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || (expected != nil && !sameStorageEntry(expected, info)) {
		return nil, nil, fmt.Errorf("文件 %q 已被替换或修改", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	if err == nil && !sameStorageEntry(info, actual) {
		err = fmt.Errorf("文件 %q 已被替换或修改", name)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, actual, nil
}

func (c *verifiedTreeCopy) copyFile(ctx context.Context, entry *verifiedStorageEntry, buffer []byte) error {
	name := entry.source.name
	workingName := name
	if c.moveID != "" {
		workingName = filepath.Join(filepath.Dir(name), ".ci-library-copy-"+c.moveID+".part")
		if c.resume {
			if err := c.discardMovePart(workingName); err != nil {
				return err
			}
			if _, err := c.dst.Lstat(name); err == nil {
				return c.reuseVerifiedFile(ctx, entry, buffer)
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	in, sourceID, err := openStorageRegular(c.src, name, entry.source.info)
	if err != nil {
		return err
	}
	defer in.Close()
	entry.source.info = sourceID
	out, err := c.dst.OpenFile(workingName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		return storageCopyCollision()
	}
	if err != nil {
		return err
	}
	outputID, err := out.Stat()
	c.created = append(c.created, storageEntry{workingName, outputID})
	if err != nil {
		return errors.Join(err, out.Close())
	}
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(out, h), fileio.Reader{Context: ctx, Source: in}, buffer)
	if err == nil && n != sourceID.Size() {
		err = errors.New("复制期间源文件大小发生变化")
	}
	if err == nil {
		err = out.Sync()
	}
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	copy(entry.digest[:], h.Sum(nil))
	digest, output, err := hashStorageFile(ctx, c.dst, workingName, nil, buffer)
	if err != nil {
		return err
	}
	if !os.SameFile(outputID, output) || output.Size() != n || digest != entry.digest {
		return errors.New("目标文件完整性校验失败")
	}
	if workingName != name {
		if err := moveStorageFileNoReplace(c.dst, workingName, name); err != nil {
			if _, statErr := c.dst.Lstat(name); statErr == nil {
				return storageCopyCollision()
			}
			return err
		}
		c.created[len(c.created)-1] = storageEntry{name, outputID}
	}
	entry.target = output
	return nil
}

func storageCopyCollision() error {
	return errors.New("目标位置已有同名文件或目录，原文件未覆盖")
}

func (c *verifiedTreeCopy) discardMovePart(name string) error {
	info, err := c.dst.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("上次迁移的暂存路径 %q 不是普通文件", name)
	}
	return c.dst.Remove(name)
}

func (c *verifiedTreeCopy) reuseVerifiedFile(ctx context.Context, entry *verifiedStorageEntry, buffer []byte) error {
	name := entry.source.name
	sourceHash, sourceInfo, err := hashStorageFile(ctx, c.src, name, entry.source.info, buffer)
	if err != nil {
		return err
	}
	targetHash, targetInfo, err := hashStorageFile(ctx, c.dst, name, nil, buffer)
	if err != nil || sourceHash != targetHash || sourceInfo.Size() != targetInfo.Size() {
		return errors.Join(storageCopyCollision(), err)
	}
	entry.source.info, entry.target, entry.digest = sourceInfo, targetInfo, sourceHash
	return nil
}

func hashStorageFile(ctx context.Context, root *os.Root, name string, expected fs.FileInfo, buffer []byte) (digest [sha256.Size]byte, _ fs.FileInfo, err error) {
	f, before, err := openStorageRegular(root, name, expected)
	if err != nil {
		return digest, nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	n, err := io.CopyBuffer(h, fileio.Reader{Context: ctx, Source: f}, buffer)
	if err != nil {
		return digest, nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return digest, nil, err
	}
	if n != before.Size() || !sameStorageEntry(before, after) {
		return digest, nil, fmt.Errorf("校验期间文件 %q 发生变化", name)
	}
	copy(digest[:], h.Sum(nil))
	return digest, after, nil
}

func (c *verifiedTreeCopy) validateRoots() error {
	for _, root := range []struct {
		path string
		info fs.FileInfo
	}{{c.source, c.srcID}, {c.destination, c.dstID}} {
		current, err := os.Lstat(root.path)
		if err != nil {
			return err
		}
		if !sameStorageEntry(root.info, current) {
			return fmt.Errorf("迁移期间目录 %q 已被替换", root.path)
		}
	}
	return nil
}

func (c *verifiedTreeCopy) validate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.validateRoots(); err != nil {
		return err
	}
	index := 0
	if err := walkStorageTree(ctx, c.src, func(actual storageEntry) error {
		if index >= len(c.entries) {
			return errors.New("复制期间旧素材库内容发生变化，请重试")
		}
		entry := c.entries[index]
		index++
		if actual.name != entry.source.name || !sameStorageEntry(entry.source.info, actual.info) {
			return fmt.Errorf("复制期间源项目 %q 发生变化，请重试", actual.name)
		}
		actualTarget, err := c.dst.Lstat(entry.source.name)
		if err != nil {
			return err
		}
		if !sameStorageEntry(entry.target, actualTarget) {
			return fmt.Errorf("校验后目标项目 %q 发生变化，请重试", actual.name)
		}
		return nil
	}); err != nil {
		return err
	}
	if index != len(c.entries) {
		return errors.New("复制期间旧素材库内容发生变化，请重试")
	}
	return ctx.Err()
}

func (c *verifiedTreeCopy) cleanSource(ctx context.Context) error {
	if err := c.validateRoots(); err != nil {
		return err
	}
	buffer := make([]byte, 256*1024)
	var first error
	failed := 0
	for i := len(c.entries) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return errors.Join(first, err)
		}
		entry := c.entries[i]
		if err := c.removeSourceEntry(ctx, entry, buffer); err != nil {
			if first == nil {
				first = err
			}
			failed++
		}
	}
	if failed > 1 {
		return fmt.Errorf("%w（共 %d 项未清理）", first, failed)
	}
	if first != nil {
		return first
	}
	left, err := fs.ReadDir(c.src.FS(), ".")
	if err == nil && len(left) != 0 {
		err = errors.New("旧素材库在迁移期间新增了文件，已保留")
	}
	return err
}

func (c *verifiedTreeCopy) removeSourceEntry(ctx context.Context, entry verifiedStorageEntry, buffer []byte) error {
	name := entry.source.name
	if !entry.source.info.IsDir() {
		digest, _, err := hashStorageFile(ctx, c.src, name, entry.source.info, buffer)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if digest != entry.digest {
			return fmt.Errorf("源文件 %q 的内容已发生变化，已保留", name)
		}
	}
	verified, err := c.dst.Lstat(name)
	if err != nil || !sameStorageEntry(entry.target, verified) {
		return fmt.Errorf("新目录中的 %q 已发生变化，保留旧文件", name)
	}
	current, err := c.src.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !sameStorageEntry(entry.source.info, current) {
		return fmt.Errorf("旧目录中的 %q 已发生变化，已保留", name)
	}
	return c.src.Remove(name)
}

func removeOwnedStorageEntry(root *os.Root, entry storageEntry) error {
	current, err := root.Lstat(entry.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if entry.info == nil || entry.info.Mode().Type() != current.Mode().Type() || !os.SameFile(entry.info, current) {
		return fmt.Errorf("无法确认 %q 是本次复制所创建，已保留", entry.name)
	}
	return root.Remove(entry.name)
}

func (c *verifiedTreeCopy) rollback() error {
	var err error
	if c.dst != nil {
		for i := len(c.created) - 1; i >= 0; i-- {
			err = errors.Join(err, removeOwnedStorageEntry(c.dst, c.created[i]))
		}
		err = errors.Join(err, c.dst.Close())
		c.dst = nil
	}
	for i := len(c.parents) - 1; i >= 0; i-- {
		err = errors.Join(err, removeOwnedStorageEntry(c.anchor, c.parents[i]))
	}
	return err
}

func (c *verifiedTreeCopy) close() {
	for _, r := range []*os.Root{c.src, c.dst, c.anchor} {
		if r != nil {
			_ = r.Close()
		}
	}
}

func migrationRollbackError(err, rollbackErr error) error {
	if rollbackErr == nil {
		return err
	}
	return errors.Join(err, fmt.Errorf("旧素材库仍保留，部分新文件未能回滚: %w", rollbackErr))
}
