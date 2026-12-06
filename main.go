package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML []byte

const idleLimit = 60 * time.Minute

func main() {
	var roots multiFlag
	flag.Var(&roots, "scan", "folder or file to scan (repeatable, or separate with ;)")
	minSize := flag.Int64("min", 1, "ignore files smaller than this many bytes")
	exts := flag.String("ext", "", "only these extensions, comma separated (empty means every file)")
	recursive := flag.Bool("recursive", true, "include subfolders")
	jsonOut := flag.String("json", "", "write the report to this file and exit")
	restore := flag.String("restore", "", "put back the files listed in a cleanup manifest")
	port := flag.Int("port", 0, "port for the window (0 picks a free one)")
	noBrowser := flag.Bool("no-browser", false, "do not open the browser on start")
	flag.Parse()
	if len(roots) == 0 && flag.NArg() > 0 {
		for _, a := range flag.Args() {
			roots = append(roots, a)
		}
	}

	if *restore != "" {
		res := Restore(*restore)
		fmt.Printf("restored %d of %d files\n", res.Moved, len(res.Items))
		for _, it := range res.Items {
			if it.Error != "" {
				fmt.Printf("  %s: %s\n", it.Path, it.Error)
			}
		}
		return
	}

	if *jsonOut != "" {
		// A report file was asked for, so scan without opening the window.
		runCLI(roots, Options{Recursive: *recursive, MinSize: *minSize, Exts: splitList(*exts)}, *jsonOut)
		return
	}

	start := ""
	if len(roots) > 0 {
		start = roots[0]
	}
	if err := serve(*port, *noBrowser, start); err != nil {
		fmt.Fprintln(os.Stderr, "DuplicateFinder could not start:", err)
		os.Exit(1)
	}
}

func runCLI(roots []string, opts Options, jsonOut string) {
	opts.Roots = roots
	pr := &Progress{}
	groups, err := FindDuplicates(context.Background(), opts, pr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "DuplicateFinder:", err)
		os.Exit(1)
	}
	s := Summarize(groups)
	s.Scanned = pr.Files
	fmt.Printf("Scanned %d files in %d folder(s).\n", s.Scanned, len(roots))
	fmt.Printf("%d groups, %d extra copies, %s could be freed.\n", s.Groups, s.Files-s.Groups, HumanSize(s.Wasted))
	for i, g := range groups {
		if i >= 10 {
			fmt.Printf("  ... and %d more groups (use -json for the full list)\n", len(groups)-10)
			break
		}
		fmt.Printf("  %2d. %-8s %10s  %d copies  %s\n", i+1, g.Kind, HumanSize(g.Size), len(g.Files), g.Files[0].Name)
	}
	if jsonOut != "" {
		out := map[string]any{"summary": s, "groups": groups}
		data, _ := json.MarshalIndent(out, "", "  ")
		if err := os.WriteFile(jsonOut, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "cannot write the report:", err)
			os.Exit(1)
		}
		fmt.Println("Report written to", jsonOut)
	}
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ";") }

func (m *multiFlag) Set(v string) error {
	for _, p := range strings.Split(v, ";") {
		if p = strings.TrimSpace(p); p != "" {
			*m = append(*m, p)
		}
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// app holds the state of the running window.
type app struct {
	key string

	mu       sync.Mutex
	pr       *Progress
	cancel   context.CancelFunc
	groups   []Group
	summary  Summary
	scanned  int
	lastMan  string
	lastDone ApplyResult
	hasRun   bool
}

func newKey() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func serve(port int, noBrowser bool, startPath string) error {
	hideConsole()
	a := &app{key: newKey()}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil && port != 0 {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	url := "http://" + ln.Addr().String() + "/?k=" + a.key

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		page := strings.Replace(string(indexHTML), "__KEY__", a.key, 1)
		page = strings.Replace(page, "__START__", strconv.Quote(startPath), 1)
		w.Write([]byte(page))
	})
	mux.HandleFunc("/api/", a.guard(a.handle))
	mux.HandleFunc("/thumb", a.guard(a.thumb))

	fmt.Println("DuplicateFinder is running at", url)
	fmt.Println("Close the browser tab when you are done; the app stops on its own after a while.")
	if !noBrowser {
		openBrowser(url)
	}
	go func() {
		for range time.Tick(time.Minute) {
			if a.idleFor() > idleLimit {
				os.Exit(0)
			}
		}
	}()
	return (&http.Server{Handler: mux}).Serve(ln)
}

var lastTouch = struct {
	mu sync.Mutex
	t  time.Time
}{t: time.Now()}

func (a *app) idleFor() time.Duration {
	lastTouch.mu.Lock()
	defer lastTouch.mu.Unlock()
	return time.Since(lastTouch.t)
}

func touch() {
	lastTouch.mu.Lock()
	lastTouch.t = time.Now()
	lastTouch.mu.Unlock()
}

// guard rejects any request that does not carry this run's key, so a page in
// another tab cannot drive the app.
func (a *app) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		touch()
		k := r.URL.Query().Get("k")
		if k == "" {
			k = r.Header.Get("X-Key")
		}
		if k != a.key {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !strings.Contains(o, "127.0.0.1") && !strings.Contains(o, "localhost") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (a *app) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/state":
		a.state(w, r)
	case "/api/scan":
		a.scan(w, r)
	case "/api/result":
		q := r.URL.Query()
		from, _ := strconv.Atoi(q.Get("from"))
		to, _ := strconv.Atoi(q.Get("to"))
		a.result(w, from, to)
	case "/api/progress":
		a.progress(w, r)
	case "/api/cancel":
		a.cancelScan(w, r)
	case "/api/apply":
		a.apply(w, r)
	case "/api/restore":
		a.restore(w, r)
	case "/api/reveal":
		a.reveal(w, r)
	case "/api/browse":
		a.browse(w, r)
	case "/api/csv":
		a.csv(w, r)
	case "/api/quit":
		writeJSON(w, map[string]any{"ok": true})
		go func() {
			time.Sleep(300 * time.Millisecond)
			os.Exit(0)
		}()
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// state tells the window which folders to offer as shortcuts.
func (a *app) state(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	type folder struct {
		Label string `json:"label"`
		Path  string `json:"path"`
	}
	var folders []folder
	for _, n := range []string{"Desktop", "Downloads", "Pictures", "Documents", "Videos", "Music"} {
		p := filepath.Join(home, n)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			folders = append(folders, folder{n, p})
		}
	}
	var drives []string
	if runtime.GOOS == "windows" {
		for c := 'C'; c <= 'Z'; c++ {
			p := string(c) + ":\\"
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				drives = append(drives, p)
			}
		}
	}
	a.mu.Lock()
	hasRun, scanned, sum := a.hasRun, a.scanned, a.summary
	lastMan := a.lastMan
	a.mu.Unlock()
	writeJSON(w, map[string]any{
		"home": home, "folders": folders, "drives": drives,
		"hasRun": hasRun, "scanned": scanned, "summary": sum, "lastManifest": lastMan,
		"version": "1.0.0",
	})
}

func (a *app) scan(w http.ResponseWriter, r *http.Request) {
	var opts Options
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(opts.Roots) == 0 {
		writeJSON(w, map[string]any{"error": "add at least one folder"})
		return
	}
	for _, root := range opts.Roots {
		if st, err := os.Stat(root); err != nil || !st.IsDir() && !st.Mode().IsRegular() {
			writeJSON(w, map[string]any{"error": "not a folder: " + root})
			return
		}
	}
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	pr := &Progress{}
	a.pr = pr
	a.cancel = cancel
	a.groups = nil
	a.hasRun = false
	a.mu.Unlock()

	go func() {
		groups, err := FindDuplicates(ctx, opts, pr)
		pr.set(func(p *Progress) {
			if err != nil && ctx.Err() == nil {
				p.Err = err.Error()
			}
			p.Done = true
			if p.Stage == "" {
				p.Stage = "done"
			}
		})
		sum := Summarize(groups)
		a.mu.Lock()
		a.groups = groups
		a.summary = sum
		a.scanned = pr.Files
		a.hasRun = true
		a.mu.Unlock()
	}()
	writeJSON(w, map[string]any{"ok": true})
}

func (a *app) progress(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	pr := a.pr
	a.mu.Unlock()
	if pr == nil {
		writeJSON(w, map[string]any{"stage": "", "done": false})
		return
	}
	snap := pr.Snapshot()
	if done, _ := snap["done"].(bool); done {
		a.mu.Lock()
		snap["summary"] = a.summary
		snap["scanned"] = a.scanned
		snap["groupCount"] = len(a.groups)
		a.mu.Unlock()
	}
	writeJSON(w, snap)
}

func (a *app) cancelScan(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	writeJSON(w, map[string]any{"ok": true})
}

// result returns the groups in pages so a huge folder does not stall the window.
func (a *app) result(w http.ResponseWriter, from, to int) {
	a.mu.Lock()
	groups := a.groups
	a.mu.Unlock()
	if from < 0 {
		from = 0
	}
	if to > len(groups) || to <= 0 {
		to = len(groups)
	}
	if from > len(groups) {
		from = len(groups)
	}
	writeJSON(w, map[string]any{"groups": groups[from:to], "total": len(groups), "from": from})
}

func (a *app) apply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths      []string `json:"paths"`
		Mode       string   `json:"mode"`
		Root       string   `json:"root"`
		Quarantine string   `json:"quarantine"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Quarantine == "" {
		// Keep the moved files inside the folder that was scanned, so a whole
		// cleanup is one folder you can delete or put back.
		switch {
		case strings.TrimSpace(req.Root) != "":
			req.Quarantine = filepath.Join(strings.TrimSpace(req.Root), ".duplicates")
		case len(req.Paths) > 0:
			req.Quarantine = filepath.Join(filepath.Dir(req.Paths[0]), ".duplicates")
		}
	}
	res := RemoveFiles(req.Paths, req.Mode, req.Quarantine)
	if res.Manifest != "" {
		a.mu.Lock()
		a.lastMan = res.Manifest
		a.lastDone = res
		a.mu.Unlock()
	}
	writeJSON(w, res)
}

func (a *app) restore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Manifest string `json:"manifest"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.Manifest == "" {
		a.mu.Lock()
		req.Manifest = a.lastMan
		a.mu.Unlock()
	}
	if req.Manifest == "" {
		writeJSON(w, map[string]any{"error": "no cleanup to undo"})
		return
	}
	writeJSON(w, Restore(req.Manifest))
}

func (a *app) reveal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.Path == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": openInFileManager(req.Path)})
}

func (a *app) browse(w http.ResponseWriter, r *http.Request) {
	p, err := pickFolder()
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"path": p})
}

func (a *app) csv(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	groups := a.groups
	a.mu.Unlock()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="duplicates.csv"`)
	cw := csv.NewWriter(w)
	defer cw.Flush()
	cw.Write([]string{"group", "kind", "size_bytes", "copies", "wasted_bytes", "sha256", "path"})
	for i, g := range groups {
		for _, fi := range g.Files {
			cw.Write([]string{strconv.Itoa(i + 1), g.Kind, strconv.FormatInt(g.Size, 10), strconv.Itoa(len(g.Files)), strconv.FormatInt(g.Wasted, 10), g.Hash, fi.Path})
		}
	}
}

// thumb sends a small preview of an image so the list can show what the file is.
func (a *app) thumb(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" || !isImage(p) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	var img image.Image
	if strings.EqualFold(filepath.Ext(p), ".gif") {
		img, err = gif.Decode(f)
	} else {
		img, err = decodeJPEGorPNG(f, p)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	small := fitBox(img, 240)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "max-age=300")
	jpeg.Encode(w, small, &jpeg.Options{Quality: 78})
}

func decodeJPEGorPNG(r io.Reader, p string) (image.Image, error) {
	if strings.EqualFold(filepath.Ext(p), ".png") {
		return png.Decode(r)
	}
	return jpeg.Decode(r)
}

// fitBox scales an image down so its longer side is at most size pixels.
func fitBox(src image.Image, size int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	scale := float64(size) / float64(w)
	if h > w {
		scale = float64(size) / float64(h)
	}
	if scale >= 1 {
		return src
	}
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + y*h/nh
		for x := 0; x < nw; x++ {
			sx := b.Min.X + x*w/nw
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		openURLWindows(url)
	case "darwin":
		exec.Command("open", url).Start()
	default:
		exec.Command("xdg-open", url).Start()
	}
}

func openInFileManager(p string) bool {
	switch runtime.GOOS {
	case "windows":
		if err := exec.Command("explorer", "/select,"+p).Start(); err == nil {
			return true
		}
		return false
	case "darwin":
		return exec.Command("open", "-R", p).Start() == nil
	default:
		return exec.Command("xdg-open", filepath.Dir(p)).Start() == nil
	}
}

// sortGroups is kept for callers that want the biggest waste first.
func sortGroups(groups []Group) {
	sort.Slice(groups, func(i, j int) bool { return groups[i].Wasted > groups[j].Wasted })
}
