package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, opts Options) []Group {
	t.Helper()
	groups, err := FindDuplicates(context.Background(), opts, &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func TestFindsIdenticalFilesAndLeavesTheOthersAlone(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), []byte("hello"))
	write(t, filepath.Join(dir, "copy of a.txt"), []byte("hello"))
	write(t, filepath.Join(dir, "world.txt"), []byte("world"))
	write(t, filepath.Join(dir, "only.txt"), []byte("one of a kind"))

	groups := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	if len(groups) != 1 {
		t.Fatalf("want 1 group, got %d", len(groups))
	}
	g := groups[0]
	if len(g.Files) != 2 {
		t.Fatalf("want 2 files, got %d", len(g.Files))
	}
	if g.Size != 5 || g.Wasted != 5 {
		t.Fatalf("size %d wasted %d", g.Size, g.Wasted)
	}
	for _, f := range g.Files {
		if f.Name == "world.txt" || f.Name == "only.txt" {
			t.Fatalf("wrong file in the group: %s", f.Name)
		}
	}
}

func TestBigFilesWithTheSameHeadAreNotDuplicates(t *testing.T) {
	dir := t.TempDir()
	head := make([]byte, 100*1024)
	for i := range head {
		head[i] = byte(i % 251)
	}
	same := append([]byte{}, head...)
	other := append([]byte{}, head...)
	other[len(other)-1] ^= 0xff

	write(t, filepath.Join(dir, "one.bin"), same)
	write(t, filepath.Join(dir, "one-copy.bin"), same)
	write(t, filepath.Join(dir, "different.bin"), other)

	groups := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	if len(groups) != 1 || len(groups[0].Files) != 2 {
		t.Fatalf("want one group of two, got %+v", groups)
	}
	for _, f := range groups[0].Files {
		if f.Name == "different.bin" {
			t.Fatal("a file that differs after the first 64 KB was grouped as a duplicate")
		}
	}
}

func TestMinSizeAndExtensionFilters(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "small1.txt"), []byte("ab"))
	write(t, filepath.Join(dir, "small2.txt"), []byte("ab"))
	write(t, filepath.Join(dir, "big1.jpg"), []byte(strings.Repeat("x", 5000)))
	write(t, filepath.Join(dir, "big2.jpg"), []byte(strings.Repeat("x", 5000)))
	write(t, filepath.Join(dir, "big3.png"), []byte(strings.Repeat("x", 5000)))

	all := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	if len(all) != 2 {
		t.Fatalf("want the small pair and the big triple, got %+v", all)
	}
	big := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1000})
	if len(big) != 1 || len(big[0].Files) != 3 {
		t.Fatalf("min size did not drop the small pair: %+v", big)
	}
	onlyJPG := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1, Exts: []string{"jpg"}})
	if len(onlyJPG) != 1 || len(onlyJPG[0].Files) != 2 {
		t.Fatalf("extension filter failed: %+v", onlyJPG)
	}
}

func TestSubfoldersOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "top.txt"), []byte("same"))
	write(t, filepath.Join(dir, "sub", "nested.txt"), []byte("same"))

	shallow := find(t, Options{Roots: []string{dir}, Recursive: false, MinSize: 1})
	if len(shallow) != 0 {
		t.Fatalf("without subfolders there is nothing to find, got %+v", shallow)
	}
	deep := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	if len(deep) != 1 || len(deep[0].Files) != 2 {
		t.Fatalf("with subfolders the pair should be found: %+v", deep)
	}
}

func TestQuarantineFolderIsNotScanned(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "photo.jpg"), []byte("picture"))
	write(t, filepath.Join(dir, "photo (2).jpg"), []byte("picture"))
	write(t, filepath.Join(dir, ".duplicates", "photo.jpg"), []byte("picture"))

	groups := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	if len(groups) != 1 || len(groups[0].Files) != 2 {
		t.Fatalf("the safe folder should be skipped, got %+v", groups)
	}
	for _, f := range groups[0].Files {
		if strings.Contains(f.Path, ".duplicates") {
			t.Fatal("a file from the quarantine folder was scanned")
		}
	}
}

func TestQuarantineThenRestore(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	write(t, a, []byte("hello"))
	write(t, b, []byte("hello"))
	q := filepath.Join(dir, ".duplicates")

	res := RemoveFiles([]string{b}, "quarantine", q)
	if res.Moved != 1 || res.Bytes != 5 || res.Errors != 0 {
		t.Fatalf("unexpected result %+v", res)
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Fatal("the duplicate is still in place")
	}
	if _, err := os.Stat(filepath.Join(q, "b.txt")); err != nil {
		t.Fatal("the file was not moved into the safe folder")
	}
	if res.Manifest == "" {
		t.Fatal("no manifest was written")
	}
	data, err := os.ReadFile(res.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		t.Fatal(err)
	}
	if len(man.Entries) != 1 || man.Entries[0].From != b {
		t.Fatalf("bad manifest %+v", man)
	}

	back := Restore(res.Manifest)
	if back.Moved != 1 || back.Errors != 0 {
		t.Fatalf("restore failed %+v", back)
	}
	if got, err := os.ReadFile(b); err != nil || string(got) != "hello" {
		t.Fatal("the file did not come back")
	}
	if _, err := os.Stat(filepath.Join(q, "b.txt")); !os.IsNotExist(err) {
		t.Fatal("a copy was left behind in the safe folder")
	}
}

func TestRestoreDoesNotOverwriteANewFile(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	write(t, a, []byte("old"))
	q := filepath.Join(dir, ".duplicates")
	res := RemoveFiles([]string{a}, "quarantine", q)
	write(t, a, []byte("new"))
	back := Restore(res.Manifest)
	if back.Moved != 1 {
		t.Fatalf("restore failed %+v", back)
	}
	if got, _ := os.ReadFile(a); string(got) != "new" {
		t.Fatal("restore overwrote the newer file")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a (2).txt")); string(got) != "old" {
		t.Fatal("the restored copy is missing")
	}
}

func TestDeleteMode(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	write(t, a, []byte("bye"))
	res := RemoveFiles([]string{a}, "delete", "")
	if res.Moved != 1 || res.Manifest != "" {
		t.Fatalf("unexpected result %+v", res)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatal("the file is still there")
	}
}

func TestMissingFileIsReportedNotFatal(t *testing.T) {
	res := RemoveFiles([]string{filepath.Join(t.TempDir(), "gone.txt")}, "delete", "")
	if res.Errors != 1 || res.Moved != 0 {
		t.Fatalf("unexpected result %+v", res)
	}
}

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "x.jpg"), []byte("1"))
	if got := uniquePath(dir, "x.jpg"); got != filepath.Join(dir, "x (2).jpg") {
		t.Fatalf("got %s", got)
	}
	write(t, filepath.Join(dir, "x (2).jpg"), []byte("2"))
	if got := uniquePath(dir, "x.jpg"); got != filepath.Join(dir, "x (3).jpg") {
		t.Fatalf("got %s", got)
	}
}

func TestKindOf(t *testing.T) {
	cases := map[string]string{
		"a.JPG": "photo", "b.heic": "photo", "c.mp4": "video", "d.mp3": "audio",
		"e.pdf": "doc", "f.zip": "archive", "g.exe": "other", "noext": "other",
	}
	for name, want := range cases {
		if got := KindOf(name); got != want {
			t.Errorf("KindOf(%s) = %s, want %s", name, got, want)
		}
	}
}

func TestWriteCSV(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), []byte("hello"))
	write(t, filepath.Join(dir, "b.txt"), []byte("hello"))
	groups := find(t, Options{Roots: []string{dir}, Recursive: true, MinSize: 1})
	out := filepath.Join(t.TempDir(), "report.csv")
	if err := WriteCSV(out, groups); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("want a header and two rows, got %d lines:\n%s", len(lines), data)
	}
	if !strings.HasPrefix(lines[0], "group,kind,size_bytes") {
		t.Fatalf("bad header: %s", lines[0])
	}
}

func TestSummaryAndHumanSize(t *testing.T) {
	groups := []Group{
		{Size: 100, Kind: "photo", Wasted: 200, Files: []FileInfo{{}, {}, {}}},
		{Size: 50, Kind: "doc", Wasted: 50, Files: []FileInfo{{}, {}}},
	}
	s := Summarize(groups)
	if s.Groups != 2 || s.Files != 5 || s.Wasted != 250 || s.ByKind["photo"] != 2 {
		t.Fatalf("bad summary %+v", s)
	}
	if HumanSize(999) != "999 B" || HumanSize(1536) != "1.5 KB" || HumanSize(10*1024*1024) != "10 MB" {
		t.Fatalf("bad sizes: %s %s %s", HumanSize(999), HumanSize(1536), HumanSize(10*1024*1024))
	}
}

func TestScanKeepsGoingWhenOneRootIsMissing(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), []byte("hello"))
	write(t, filepath.Join(dir, "b.txt"), []byte("hello"))
	groups := find(t, Options{Roots: []string{filepath.Join(dir, "nope"), dir}, Recursive: true, MinSize: 1})
	if len(groups) != 1 {
		t.Fatalf("want the readable folder to be scanned, got %+v", groups)
	}
}
