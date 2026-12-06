package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// headBytes is how much of a file is hashed first. Files that differ in their
// first 64 KB are dropped before the full hash is computed.
const headBytes = 64 * 1024

// Options controls one scan.
type Options struct {
	Roots      []string `json:"roots"`
	Recursive  bool     `json:"recursive"`
	MinSize    int64    `json:"minSize"`
	Exts       []string `json:"exts"`
	SkipHidden bool     `json:"skipHidden"`
}

// FileInfo is one file that takes part in a duplicate group.
type FileInfo struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"`
	Hash string `json:"hash,omitempty"`
	Kind string `json:"kind"`
}

// Group is a set of files with the same content.
type Group struct {
	Hash   string     `json:"hash"`
	Size   int64      `json:"size"`
	Kind   string     `json:"kind"`
	Files  []FileInfo `json:"files"`
	Wasted int64      `json:"wasted"`
}

// Progress is read by the window while a scan runs.
type Progress struct {
	mu      sync.Mutex
	Stage   string
	Files   int
	Hashed  int
	Bytes   int64
	Current string
	Err     string
	Done    bool
	Cancel  bool
	Root    int
	Roots   int
}

func (p *Progress) set(f func(*Progress)) {
	p.mu.Lock()
	f(p)
	p.mu.Unlock()
}

// Snapshot returns a copy safe to encode as JSON.
func (p *Progress) Snapshot() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{
		"stage":   p.Stage,
		"files":   p.Files,
		"hashed":  p.Hashed,
		"bytes":   p.Bytes,
		"current": p.Current,
		"error":   p.Err,
		"done":    p.Done,
		"root":    p.Root,
		"roots":   p.Roots,
	}
}

func (p *Progress) cancelled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Cancel
}

var kindByExt = map[string]string{
	"jpg": "photo", "jpeg": "photo", "png": "photo", "gif": "photo", "bmp": "photo",
	"webp": "photo", "heic": "photo", "heif": "photo", "tif": "photo", "tiff": "photo",
	"raw": "photo", "cr2": "photo", "nef": "photo", "arw": "photo", "dng": "photo",
	"mp4": "video", "mkv": "video", "avi": "video", "mov": "video", "wmv": "video",
	"flv": "video", "webm": "video", "m4v": "video", "3gp": "video", "mpg": "video", "mpeg": "video",
	"mp3": "audio", "wav": "audio", "flac": "audio", "m4a": "audio", "aac": "audio",
	"ogg": "audio", "wma": "audio", "opus": "audio", "amr": "audio",
	"pdf": "doc", "doc": "doc", "docx": "doc", "xls": "doc", "xlsx": "doc", "ppt": "doc",
	"pptx": "doc", "txt": "doc", "md": "doc", "csv": "doc", "rtf": "doc", "epub": "doc",
	"zip": "archive", "rar": "archive", "7z": "archive", "tar": "archive", "gz": "archive",
	"bz2": "archive", "xz": "archive", "iso": "archive",
}

// KindOf names the family a file belongs to, used for filters and icons.
func KindOf(name string) string {
	e := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if k, ok := kindByExt[e]; ok {
		return k
	}
	return "other"
}

func isImage(name string) bool {
	switch KindOf(name) {
	case "photo":
		e := strings.ToLower(filepath.Ext(name))
		switch e {
		case ".jpg", ".jpeg", ".png", ".gif":
			return true
		}
	}
	return false
}

// FindDuplicates walks the roots and returns groups of files with identical
// content, largest waste first.
func FindDuplicates(ctx context.Context, opts Options, pr *Progress) ([]Group, error) {
	exts := map[string]bool{}
	for _, e := range opts.Exts {
		e = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(e, ".")))
		if e != "" {
			exts[e] = true
		}
	}
	if opts.MinSize < 0 {
		opts.MinSize = 0
	}
	bySize := map[int64][]FileInfo{}
	pr.set(func(p *Progress) {
		p.Stage = "listing"
		p.Roots = len(opts.Roots)
	})
	for i, root := range opts.Roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		pr.set(func(p *Progress) {
			p.Root = i + 1
			p.Current = root
		})
		err := walkRoot(ctx, root, opts, exts, func(fi FileInfo) {
			bySize[fi.Size] = append(bySize[fi.Size], fi)
			pr.set(func(p *Progress) {
				p.Files++
				p.Current = fi.Path
			})
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			// A folder that cannot be read should not stop the whole scan.
			continue
		}
	}

	pr.set(func(p *Progress) {
		p.Stage = "hashing"
		p.Current = ""
	})

	var groups []Group
	for size, list := range bySize {
		if len(list) < 2 || size < opts.MinSize {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// First pass: hash the head of each file and keep only the buckets
		// that still have more than one file.
		quick := map[string][]FileInfo{}
		for _, fi := range list {
			h, err := hashFile(fi.Path, headBytes)
			if err != nil {
				continue
			}
			quick[h] = append(quick[h], fi)
			step := int64(headBytes)
			if size < step {
				step = size
			}
			pr.set(func(p *Progress) {
				p.Hashed++
				p.Bytes += step
				p.Current = fi.Path
			})
		}
		for qh, ql := range quick {
			if len(ql) < 2 {
				continue
			}
			full := map[string][]FileInfo{}
			if size <= headBytes {
				// The head was the whole file, so the quick hash is final.
				for _, fi := range ql {
					fi.Hash = qh
					full[qh] = append(full[qh], fi)
				}
			} else {
				for _, fi := range ql {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					h, err := hashFile(fi.Path, 0)
					if err != nil {
						continue
					}
					fi.Hash = h
					full[h] = append(full[h], fi)
					pr.set(func(p *Progress) {
						p.Bytes += size
						p.Current = fi.Path
					})
				}
			}
			for h, fl := range full {
				if len(fl) < 2 {
					continue
				}
				sort.Slice(fl, func(i, j int) bool {
					if fl[i].Mod != fl[j].Mod {
						return fl[i].Mod < fl[j].Mod
					}
					return fl[i].Path < fl[j].Path
				})
				groups = append(groups, Group{
					Hash:   h,
					Size:   size,
					Kind:   fl[0].Kind,
					Files:  fl,
					Wasted: size * int64(len(fl)-1),
				})
			}
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Wasted != groups[j].Wasted {
			return groups[i].Wasted > groups[j].Wasted
		}
		return groups[i].Size > groups[j].Size
	})
	pr.set(func(p *Progress) {
		p.Stage = "done"
		p.Done = true
		p.Current = ""
	})
	return groups, nil
}

func walkRoot(ctx context.Context, root string, opts Options, exts map[string]bool, add func(FileInfo)) error {
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if fi, ok := makeFileInfo(root, info, opts, exts); ok {
			add(fi)
		}
		return nil
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p == root {
				return nil
			}
			name := d.Name()
			if name == ".duplicates" || name == "$RECYCLE.BIN" || name == "System Volume Information" {
				return fs.SkipDir
			}
			if opts.SkipHidden && strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			if !opts.Recursive {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if f, ok := makeFileInfo(p, fi, opts, exts); ok {
			add(f)
		}
		return nil
	})
}

func makeFileInfo(p string, info fs.FileInfo, opts Options, exts map[string]bool) (FileInfo, bool) {
	if !info.Mode().IsRegular() {
		return FileInfo{}, false
	}
	size := info.Size()
	if size < opts.MinSize {
		return FileInfo{}, false
	}
	if len(exts) > 0 {
		e := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
		if !exts[e] {
			return FileInfo{}, false
		}
	}
	return FileInfo{
		Path: p,
		Name: filepath.Base(p),
		Size: size,
		Mod:  info.ModTime().Unix(),
		Kind: KindOf(p),
	}, true
}

// hashFile returns the SHA-256 of the whole file, or of its first limit bytes
// when limit is greater than zero.
func hashFile(p string, limit int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var r io.Reader = f
	if limit > 0 {
		r = io.LimitReader(f, limit)
	}
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Removal is one file that was moved or deleted.
type Removal struct {
	Path  string `json:"path"`
	To    string `json:"to,omitempty"`
	Size  int64  `json:"size"`
	Error string `json:"error,omitempty"`
}

// ApplyResult reports what a cleanup did.
type ApplyResult struct {
	Mode     string    `json:"mode"`
	Moved    int       `json:"moved"`
	Bytes    int64     `json:"bytes"`
	Errors   int       `json:"errors"`
	Manifest string    `json:"manifest"`
	Items    []Removal `json:"items"`
}

// Manifest records where every moved file came from, so the cleanup can be undone.
type Manifest struct {
	Created int64           `json:"created"`
	Entries []ManifestEntry `json:"entries"`
}

type ManifestEntry struct {
	From string `json:"from"`
	To   string `json:"to"`
	Size int64  `json:"size"`
}

// RemoveFiles moves the given files into quarantine (mode "quarantine") or
// deletes them (mode "delete").
func RemoveFiles(paths []string, mode, quarantine string) ApplyResult {
	res := ApplyResult{Mode: mode, Items: []Removal{}}
	if mode != "delete" {
		mode = "quarantine"
		res.Mode = mode
	}
	if mode == "quarantine" {
		if err := os.MkdirAll(quarantine, 0o755); err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Error: "cannot create the quarantine folder: " + err.Error()})
			return res
		}
	}
	var man Manifest
	man.Created = time.Now().Unix()
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: p, Error: "not found"})
			continue
		}
		if !info.Mode().IsRegular() {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: p, Error: "not a file"})
			continue
		}
		size := info.Size()
		if mode == "delete" {
			if err := os.Remove(p); err != nil {
				res.Errors++
				res.Items = append(res.Items, Removal{Path: p, Size: size, Error: err.Error()})
				continue
			}
			res.Moved++
			res.Bytes += size
			res.Items = append(res.Items, Removal{Path: p, Size: size})
			continue
		}
		to := uniquePath(quarantine, filepath.Base(p))
		if err := moveFile(p, to); err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: p, Size: size, Error: err.Error()})
			continue
		}
		res.Moved++
		res.Bytes += size
		res.Items = append(res.Items, Removal{Path: p, To: to, Size: size})
		man.Entries = append(man.Entries, ManifestEntry{From: p, To: to, Size: size})
	}
	if mode == "quarantine" && len(man.Entries) > 0 {
		name := filepath.Join(quarantine, "manifest-"+time.Now().Format("20060102-150405")+".json")
		if data, err := json.MarshalIndent(man, "", "  "); err == nil {
			if os.WriteFile(name, data, 0o644) == nil {
				res.Manifest = name
			}
		}
	}
	return res
}

// Restore puts every file in a manifest back where it came from.
func Restore(manifestPath string) ApplyResult {
	res := ApplyResult{Mode: "restore", Items: []Removal{}}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		res.Errors++
		res.Items = append(res.Items, Removal{Error: "cannot read the manifest: " + err.Error()})
		return res
	}
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		res.Errors++
		res.Items = append(res.Items, Removal{Error: "the manifest is not readable"})
		return res
	}
	for _, e := range man.Entries {
		if _, err := os.Stat(e.To); err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: e.From, Error: "the saved copy is gone"})
			continue
		}
		if err := os.MkdirAll(filepath.Dir(e.From), 0o755); err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: e.From, Error: err.Error()})
			continue
		}
		back := e.From
		if _, err := os.Stat(back); err == nil {
			back = uniquePath(filepath.Dir(e.From), filepath.Base(e.From))
		}
		if err := moveFile(e.To, back); err != nil {
			res.Errors++
			res.Items = append(res.Items, Removal{Path: e.From, Error: err.Error()})
			continue
		}
		res.Moved++
		res.Bytes += e.Size
		res.Items = append(res.Items, Removal{Path: e.To, To: back, Size: e.Size})
	}
	return res
}

func moveFile(from, to string) error {
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	// Rename fails across drives, so copy and then remove.
	if err := copyFile(from, to); err != nil {
		return err
	}
	return os.Remove(from)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(to)
		return err
	}
	return out.Close()
}

// uniquePath returns dir/name, adding " (2)", " (3)" and so on if it is taken.
func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; i < 10000; i++ {
		p = filepath.Join(dir, base+" ("+strconv.Itoa(i)+")"+ext)
		if _, err := os.Stat(p); err != nil {
			return p
		}
	}
	return p
}

// WriteCSV saves the duplicate report as a spreadsheet.
func WriteCSV(path string, groups []Group) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	if err := w.Write([]string{"group", "kind", "size_bytes", "copies", "wasted_bytes", "sha256", "path"}); err != nil {
		return err
	}
	for i, g := range groups {
		for _, fi := range g.Files {
			row := []string{
				strconv.Itoa(i + 1), g.Kind, strconv.FormatInt(g.Size, 10),
				strconv.Itoa(len(g.Files)), strconv.FormatInt(g.Wasted, 10), g.Hash, fi.Path,
			}
			if err := w.Write(row); err != nil {
				return err
			}
		}
	}
	return w.Error()
}

// Summary is a compact count used by the command line and the window header.
type Summary struct {
	Groups   int              `json:"groups"`
	Files    int              `json:"files"`
	Wasted   int64            `json:"wasted"`
	Scanned  int              `json:"scanned"`
	Bytes    int64            `json:"bytes"`
	ByKind   map[string]int   `json:"byKind"`
	ByKindMB map[string]int64 `json:"byKindMB"`
}

// Summarize counts the duplicate groups.
func Summarize(groups []Group) Summary {
	s := Summary{Groups: len(groups), ByKind: map[string]int{}, ByKindMB: map[string]int64{}}
	for _, g := range groups {
		s.Files += len(g.Files)
		s.Wasted += g.Wasted
		s.ByKind[g.Kind] += len(g.Files) - 1
		s.ByKindMB[g.Kind] += g.Wasted
	}
	return s
}

// HumanSize formats a byte count the way a file manager does.
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	val := float64(n) / float64(div)
	if val < 10 {
		return fmt.Sprintf("%.1f %cB", val, "KMGTP"[exp])
	}
	return fmt.Sprintf("%.0f %cB", val, "KMGTP"[exp])
}
