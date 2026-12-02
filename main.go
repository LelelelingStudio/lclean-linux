package main

// lclean — 了了了清理 的 Linux 命令行版
//
// 设计口径（跟 macOS 版一致）：
//   1. 能再生的缓存才彻底删；其余一律移进废纸篓，随时能还原。
//   2. 需要 root 或者本质不可恢复的（journal、apt、docker），只报告不给动。
//   3. 不动系统目录、不动用户自己写的文件，只碰白名单里的缓存路径。

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"runtime"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const version = "0.2.0"

// 界面语言：zh / en。默认跟 LANG 走，命令行 --lang 可以强改。
var lang = "en"

func initLang(args []string) {
	for i, a := range args {
		if a == "--lang" && i+1 < len(args) {
			if strings.HasPrefix(args[i+1], "zh") {
				lang = "zh"
			} else {
				lang = "en"
			}
			return
		}
		if strings.HasPrefix(a, "--lang=") {
			if strings.HasPrefix(strings.TrimPrefix(a, "--lang="), "zh") {
				lang = "zh"
			} else {
				lang = "en"
			}
			return
		}
	}
	for _, k := range []string{"LANG", "LC_MESSAGES", "LC_ALL"} {
		if v := os.Getenv(k); v != "" {
			if strings.HasPrefix(v, "zh") {
				lang = "zh"
			} else {
				lang = "en"
			}
			return
		}
	}
}

// 双语小工具：中文在前，英文在后
func m(zh, en string) string {
	if lang == "zh" {
		return zh
	}
	return en
}

// ---------- 数据模型 ----------

type Risk int

const (
	RiskSafe      Risk = iota // 可清理：移进废纸篓
	RiskCare                  // 需确认：能删但可能想留
	RiskPermanent             // 不可恢复：只报告，工具不动手
	RiskInfo                  // 仅展示：需要 root，或只是让你知道占了多少
)

func (r Risk) String() string {
	switch r {
	case RiskSafe:
		return "可清理"
	case RiskCare:
		return "需确认"
	case RiskPermanent:
		return "不可恢复"
	default:
		return "仅展示"
	}
}

type Item struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Risk     string `json:"risk"`
	Note     string `json:"note,omitempty"`
	// 真正清理时用：要移走的是整条路径还是目录里的内容
	contentsOnly bool
}

type Report struct {
	Version    string `json:"version"`
	Time       string `json:"time"`
	Home       string `json:"home"`
	Items      []Item `json:"items"`
	Total      int64  `json:"total"`
	Reclaim    int64  `json:"reclaimable"`
	CareSize   int64  `json:"care"`
	InfoSize   int64  `json:"info_only"`
	LargeFiles []Item `json:"large_files,omitempty"`
}

// ---------- 工具函数 ----------

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func homeDir() string {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return "/root"
}

func xdgDir(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return filepath.Join(homeDir(), fallback)
}

// dirSize 统计目录占用；跳过软链接，忽略无权限的子树。
func dirSize(path string) int64 {
	var total int64
	filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != path {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func addItem(items []Item, cat, path, note string, risk Risk) []Item {
	if !exists(path) {
		return items
	}
	// 同一个路径可能被多个规则命中（例如 pip 既在 ~/.cache 下又在开发缓存表里），只算一次
	for _, it := range items {
		if it.Path == path {
			return items
		}
	}
	size := dirSize(path)
	if size <= 0 {
		return items
	}
	return append(items, Item{Category: cat, Path: path, Size: size, Risk: risk.String(), Note: note})
}

// ---------- 扫描 ----------

func scanCaches(items []Item) []Item {
	cache := xdgDir("XDG_CACHE_HOME", ".cache")
	known := map[string]string{
		"thumbnails": "缩略图缓存",
		"pip":        "pip 下载缓存",
		"node-gyp":   "node-gyp 编译缓存",
		"yarn":       "Yarn 缓存",
		"electron":   "Electron 下载缓存",
		"electron-builder": "Electron 打包缓存",
		"go-build":   "Go 编译缓存",
		"ms-playwright": "Playwright 浏览器缓存",
		"puppeteer":  "Puppeteer 浏览器缓存",
	}
	entries, err := os.ReadDir(cache)
	if err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, n := range names {
			p := filepath.Join(cache, n)
			note := known[n]
			if note == "" {
				note = "应用缓存"
			}
			items = addItem(items, "应用缓存", p, note, RiskSafe)
		}
	}
	return items
}

func scanDevCaches(items []Item) []Item {
	h := homeDir()
	type devPath struct{ rel, note string }
	paths := []devPath{
		{".npm/_cacache", "npm 包缓存"},
		{".cache/pip", "pip 缓存"},
		{".cargo/registry/cache", "Cargo 下载缓存"},
		{".gradle/caches", "Gradle 缓存"},
		{".m2/repository", "Maven 本地仓库"},
		{"go/pkg/mod/cache/download", "Go 模块下载缓存"},
		{".local/share/pnpm/store", "pnpm 内容仓库"},
		{".cache/yarn", "Yarn 缓存"},
		{".bun/install/cache", "Bun 安装缓存"},
	}
	for _, d := range paths {
		items = addItem(items, "开发缓存", filepath.Join(h, d.rel), d.note, RiskSafe)
	}
	return items
}

func scanTrash(items []Item) []Item {
	trash := filepath.Join(xdgDir("XDG_DATA_HOME", ".local/share"), "Trash", "files")
	// 废纸篓里的东西"清理"就等于永久删除，单独标成需确认
	items = addItem(items, "废纸篓", trash, "清空后无法恢复", RiskCare)
	return items
}

func scanSystemCaches(items []Item) []Item {
	type sysPath struct{ path, note string }
	paths := []sysPath{
		{"/var/cache/apt/archives", "apt 安装包缓存（需 sudo apt clean）"},
		{"/var/cache/dnf", "dnf 缓存（需 sudo dnf clean all）"},
		{"/var/cache/pacman/pkg", "pacman 包缓存（需 sudo paccache -r）"},
		{"/var/log/journal", "systemd 日志（需 sudo journalctl --vacuum-size=100M）"},
		{"/var/lib/docker", "Docker 数据（需 sudo docker system prune）"},
		{"/var/lib/snapd/snaps", "Snap 旧版本（需 sudo snap set system refresh.retain=2）"},
	}
	for _, p := range paths {
		if exists(p.path) {
			items = addItem(items, "系统缓存", p.path, p.note, RiskInfo)
		}
	}
	return items
}

func scanLargeFiles(min int64) []Item {
	h := homeDir()
	var out []Item
	skip := map[string]bool{".git": true, "node_modules": true, ".cache": true}
	filepath.WalkDir(h, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] && p != h {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() < min {
			return nil
		}
		out = append(out, Item{Category: "大文件", Path: p, Size: info.Size(),
			Risk: RiskInfo.String(), Note: "你自己放的文件，工具不会动"})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func scan(minLarge int64) Report {
	home := homeDir()
	rep := Report{Version: version, Time: time.Now().Format(time.RFC3339), Home: home}
	rep.Items = scanCaches(rep.Items)
	rep.Items = scanDevCaches(rep.Items)
	rep.Items = scanTrash(rep.Items)
	rep.Items = scanSystemCaches(rep.Items)
	rep.LargeFiles = scanLargeFiles(minLarge)
	for _, it := range rep.Items {
		rep.Total += it.Size
		switch it.Risk {
		case RiskSafe.String():
			rep.Reclaim += it.Size
		case RiskCare.String():
			rep.CareSize += it.Size
		default:
			rep.InfoSize += it.Size
		}
	}
	return rep
}

// ---------- 废纸篓（XDG 规范） ----------

func trashDir() (files, info string, err error) {
	base := filepath.Join(xdgDir("XDG_DATA_HOME", ".local/share"), "Trash")
	files = filepath.Join(base, "files")
	info = filepath.Join(base, "info")
	if err := os.MkdirAll(files, 0o700); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(info, 0o700); err != nil {
		return "", "", err
	}
	return files, info, nil
}

func uniqueName(dir, name string) string {
	if !exists(filepath.Join(dir, name)) {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	stamp := time.Now().Format("20060102-150405")
	cand := fmt.Sprintf("%s.%s%s", stem, stamp, ext)
	for i := 1; exists(filepath.Join(dir, cand)); i++ {
		cand = fmt.Sprintf("%s.%s-%d%s", stem, stamp, i, ext)
	}
	return cand
}

func moveToTrash(path string) error {
	files, info, err := trashDir()
	if err != nil {
		return err
	}
	name := uniqueName(files, filepath.Base(path))
	dst := filepath.Join(files, name)

	// 先写 .trashinfo，再搬文件：中途失败也不会留下没有信息的孤儿
	body := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n",
		path, time.Now().Format("2006-01-02T15:04:05"))
	infoPath := filepath.Join(info, name+".trashinfo")
	if err := os.WriteFile(infoPath, []byte(body), 0o600); err != nil {
		return err
	}

	if err := os.Rename(path, dst); err == nil {
		return nil
	}
	// 跨设备：手写复制再删
	if err := copyTree(path, dst); err != nil {
		os.Remove(infoPath)
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return nil
}

func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// ---------- 输出 ----------

func printReport(rep Report, w io.Writer) {
	fmt.Fprintf(w, "了了了清理 · Linux %s\n", rep.Version)
	fmt.Fprintf(w, "用户目录 %s\n\n", rep.Home)

	byCat := map[string][]Item{}
	var cats []string
	for _, it := range rep.Items {
		if _, ok := byCat[it.Category]; !ok {
			cats = append(cats, it.Category)
		}
		byCat[it.Category] = append(byCat[it.Category], it)
	}
	order := map[string]int{"开发缓存": 0, "应用缓存": 1, "废纸篓": 2, "系统缓存": 3}
	sort.Slice(cats, func(i, j int) bool {
		oi, iok := order[cats[i]]
		oj, jok := order[cats[j]]
		if iok && jok {
			return oi < oj
		}
		return cats[i] < cats[j]
	})

	for _, c := range cats {
		var sum int64
		for _, it := range byCat[c] {
			sum += it.Size
		}
		fmt.Fprintf(w, "── %s · %s ──\n", c, human(sum))
		sort.Slice(byCat[c], func(i, j int) bool { return byCat[c][i].Size > byCat[c][j].Size })
		for _, it := range byCat[c] {
			note := it.Note
			if note != "" {
				note = "  " + note
			}
			fmt.Fprintf(w, "  %-9s %8s  %s%s\n", it.Risk, human(it.Size), shortPath(it.Path), note)
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "可清理（移进废纸篓，可还原） %s\n", human(rep.Reclaim))
	fmt.Fprintf(w, "需确认（会永久删除）         %s\n", human(rep.CareSize))
	fmt.Fprintf(w, "仅展示（需要 root / 只报告） %s\n", human(rep.InfoSize))

	if len(rep.LargeFiles) > 0 {
		fmt.Fprintf(w, "\n── 大文件 Top %d（只展示，不会动）──\n", len(rep.LargeFiles))
		for _, it := range rep.LargeFiles {
			fmt.Fprintf(w, "  %8s  %s\n", human(it.Size), shortPath(it.Path))
		}
	}
}

func shortPath(p string) string {
	h := homeDir()
	if strings.HasPrefix(p, h+"/") {
		return "~/" + strings.TrimPrefix(p, h+"/")
	}
	return p
}

// ---------- 清理 ----------

func clean(rep Report, only []string, dryRun bool) {
	var picked []Item
	var sum int64
	for _, it := range rep.Items {
		if it.Risk != RiskSafe.String() {
			continue
		}
		if len(only) > 0 {
			match := false
			for _, o := range only {
				if o == it.Category {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		picked = append(picked, it)
		sum += it.Size
	}

	if len(picked) == 0 {
		fmt.Println("没有可以清理的项目。")
		return
	}

	fmt.Printf("准备移进废纸篓 %d 项，共 %s：\n", len(picked), human(sum))
	for _, it := range picked {
		fmt.Printf("  %8s  %s\n", human(it.Size), shortPath(it.Path))
	}
	if dryRun {
		fmt.Println("\n这是预览（--dry-run）。确认无误后加 --yes 执行。")
		return
	}

	var ok int
	var freed int64
	var failed []string
	for _, it := range picked {
		if err := moveToTrash(it.Path); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", it.Path, err))
			continue
		}
		ok++
		freed += it.Size
	}

	fmt.Printf("\n完成：%d 项已移进废纸篓，释放 %s\n", ok, human(freed))
	fmt.Printf("还原：打开 ~/.local/share/Trash/files，或右键「恢复」\n")
	if len(failed) > 0 {
		fmt.Println("\n失败：")
		for _, f := range failed {
			fmt.Println("  " + f)
		}
		os.Exit(2)
	}
}

// ---------- 废纸篓查看 / 还原 ----------

type trashEntry struct {
	Name     string
	OrigPath string
	Deleted  string
	Size     int64
}

func listTrash() []trashEntry {
	base := filepath.Join(xdgDir("XDG_DATA_HOME", ".local/share"), "Trash")
	infoDir := filepath.Join(base, "info")
	filesDir := filepath.Join(base, "files")
	entries, err := os.ReadDir(infoDir)
	if err != nil {
		return nil
	}
	var out []trashEntry
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".trashinfo") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".trashinfo")
		raw, err := os.ReadFile(filepath.Join(infoDir, e.Name()))
		if err != nil {
			continue
		}
		var orig, date string
		for _, line := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(line, "Path="); ok {
				orig = v
			}
			if v, ok := strings.CutPrefix(line, "DeletionDate="); ok {
				date = v
			}
		}
		out = append(out, trashEntry{Name: name, OrigPath: orig, Deleted: date,
			Size: dirSize(filepath.Join(filesDir, name))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Deleted > out[j].Deleted })
	return out
}

func restoreTrash(key string) error {
	base := filepath.Join(xdgDir("XDG_DATA_HOME", ".local/share"), "Trash")
	entries := listTrash()
	var pick *trashEntry
	for i := range entries {
		if entries[i].Name == key || fmt.Sprint(i+1) == key {
			pick = &entries[i]
			break
		}
	}
	if pick == nil {
		return fmt.Errorf("废纸篓里没有 %q（用 lclean trash 看列表）", key)
	}
	src := filepath.Join(base, "files", pick.Name)
	dst := pick.OrigPath
	if exists(dst) {
		return fmt.Errorf("原位置已有同名文件，没有覆盖：%s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		if err := copyTree(src, dst); err != nil {
			return err
		}
		if err := os.RemoveAll(src); err != nil {
			return err
		}
	}
	os.Remove(filepath.Join(base, "info", pick.Name+".trashinfo"))
	return nil
}


// ---------- 自更新 ----------

const repoSlug = "LelelelingStudio/lclean-linux"

/// releases/latest 会 302 到 .../tag/v1.2.3 —— 只读 Location，不碰 API，
/// 这样不会被 GitHub 的未登录限流（API 403）卡住。
func latestVersion() (string, error) {
	cli := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequest("GET", "https://github.com/"+repoSlug+"/releases/latest", nil)
	req.Header.Set("User-Agent", "lclean/"+version)
	resp, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	i := strings.LastIndex(loc, "/tag/")
	if i < 0 {
		return "", fmt.Errorf("no tag in redirect")
	}
	return strings.TrimPrefix(loc[i+5:], "v"), nil
}

func httpGet(url string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "lclean/"+version)
	cli := &http.Client{Timeout: 45 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func verParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	out := []int{}
	for _, p := range strings.Split(v, ".") {
		n := 0
		for _, c := range p {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		out = append(out, n)
	}
	return out
}

func isNewer(a, b string) bool {
	x, y := verParts(a), verParts(b)
	for i := 0; i < 3; i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			return p > q
		}
	}
	return false
}

func assetArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	case "amd64":
		return "amd64"
	default:
		return runtime.GOARCH
	}
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

func runUpdate(checkOnly bool) error {
	latest, err := latestVersion()
	if err != nil {
		return fmt.Errorf(m("连不上更新服务器：", "cannot reach the update server: ") + err.Error())
	}
	if latest == "" {
		return fmt.Errorf(m("更新服务没给版本号", "the update service did not return a version"))
	}
	if !isNewer(latest, version) {
		fmt.Println(m("已经是最新版本 "+version, "Already up to date: "+version))
		return nil
	}
	if checkOnly {
		fmt.Println(m("有新版本 "+latest+"（当前 "+version+"）", "New version available: "+latest+" (current "+version+")"))
		fmt.Println(m("运行 lclean update 安装", "Run lclean update to install it"))
		return nil
	}

	want := "lclean-linux-" + assetArch()
	base := "https://github.com/" + repoSlug + "/releases/latest/download/"
	fmt.Println(m("正在下载 "+latest+" …", "Downloading "+latest+" …"))
	body, err := httpGet(base + want)
	if err != nil {
		return fmt.Errorf(m("下载失败：", "download failed: ") + err.Error())
	}
	if sums, err := httpGet(base + "SHA256SUMS"); err == nil {
		sum := sha256.Sum256(body)
		got := hex.EncodeToString(sum[:])
		ok := false
		sc := bufio.NewScanner(strings.NewReader(string(sums)))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) >= 2 && strings.HasSuffix(f[1], want) && strings.EqualFold(f[0], got) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf(m("校验失败，包可能不完整，没有安装", "checksum mismatch — the download looks broken, nothing installed"))
		}
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	tmp := self + ".new"
	if err := os.WriteFile(tmp, body, 0o755); err != nil {
		fmt.Println(m("没有权限写 "+filepath.Dir(self)+"，请用：sudo lclean update",
			"no permission to write "+filepath.Dir(self)+" — run: sudo lclean update"))
		return err
	}
	if err := os.Rename(tmp, self); err != nil {
		os.Remove(tmp)
		fmt.Println(m("替换失败，请用：sudo lclean update", "replace failed — run: sudo lclean update"))
		return err
	}
	fmt.Println(m("已更新到 "+latest, "Updated to "+latest))
	return nil
}

// ---------- 入口 ----------


func usage() {
	if lang == "zh" {
		fmt.Print(`了了了清理 · Linux 命令行 ` + version + `

用法：
  lclean                      扫描并列出可清理的空间
  lclean scan [--json] [--min-large MB]
                              同上，--json 输出机器可读结果
  lclean clean [--yes] [--only 开发缓存,应用缓存]
                              真正清理（默认是预览，必须 --yes 才执行）
  lclean trash                看看废纸篓里有什么
  lclean restore <序号|名字>   还原一项到原来的位置
  lclean update [--check]     检查/安装新版本
  lclean version              版本
  lclean usewhat [--lang zh|en]
                              打印这份说明

口径：
  只动白名单里的缓存目录；所有删除都进废纸篓，可以还原。
  需要 root 的（apt、journal、docker）只报告不动手。
`)
		return
	}
	fmt.Print(`Lelele Cleaner · Linux command line ` + version + `

Usage:
  lclean                      scan and list what can be cleaned
  lclean scan [--json] [--min-large MB]
                              same as above; --json gives machine-readable output
  lclean clean [--yes] [--only dev-cache,app-cache]
                              actually clean (preview by default, needs --yes to run)
  lclean trash                show what is in the trash
  lclean restore <index|name> restore one item to where it came from
  lclean update [--check]     check for / install a new version
  lclean version              print version
  lclean usewhat [--lang zh|en]
                              print this help

Rules:
  Only whitelisted cache directories are touched; everything deleted goes to
  the trash and can be restored. Things that need root (apt, journal, docker)
  are reported but never touched.
`)
}

func main() {
	initLang(os.Args)
	// --lang 是我们的开关，不留给 flag 包（否则子命令会报 unknown flag）
	args := make([]string, 0, len(os.Args))
	for i := 0; i < len(os.Args); i++ {
		a := os.Args[i]
		if a == "--lang" {
			i++
			continue
		}
		if strings.HasPrefix(a, "--lang=") {
			continue
		}
		args = append(args, a)
	}
	os.Args = args
	if len(os.Args) == 1 {
		printReport(scan(1024*1024*1024), os.Stdout)
		return
	}

	switch os.Args[1] {
	case "scan", "ls":
		fs := flag.NewFlagSet("scan", flag.ExitOnError)
		jsonOut := fs.Bool("json", false, "输出 JSON")
		minMB := fs.Int("min-large", 1024, "大文件阈值（MB）")
		fs.Parse(os.Args[2:])
		rep := scan(int64(*minMB) * 1024 * 1024)
		if *jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			enc.Encode(rep)
			return
		}
		printReport(rep, os.Stdout)

	case "clean":
		fs := flag.NewFlagSet("clean", flag.ExitOnError)
		yes := fs.Bool("yes", false, "真的执行（不加就是预览）")
		only := fs.String("only", "", "只清理这些类别，逗号分隔")
		minMB := fs.Int("min-large", 1024, "大文件阈值（MB）")
		fs.Parse(os.Args[2:])
		var cats []string
		if *only != "" {
			for _, c := range strings.Split(*only, ",") {
				if c = strings.TrimSpace(c); c != "" {
					cats = append(cats, c)
				}
			}
		}
		rep := scan(int64(*minMB) * 1024 * 1024)
		clean(rep, cats, !*yes)

	case "trash":
		entries := listTrash()
		if len(entries) == 0 {
			fmt.Println("废纸篓是空的。")
			return
		}
		var sum int64
		for i, e := range entries {
			sum += e.Size
			fmt.Printf("%2d. %8s  %s\n        删除于 %s  →  原位置 %s\n", i+1, human(e.Size), e.Name, e.Deleted, shortPath(e.OrigPath))
		}
		fmt.Printf("\n共 %d 项，%s\n", len(entries), human(sum))

	case "restore":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "用法：lclean restore <序号或名字>")
			os.Exit(1)
		}
		if err := restoreTrash(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "还原失败："+err.Error())
			os.Exit(1)
		}
		fmt.Println("已还原。")

	case "usewhat":
		usage()

	case "update":
		fs := flag.NewFlagSet("update", flag.ExitOnError)
		check := fs.Bool("check", false, m("只检查不安装", "only check, do not install"))
		fs.Parse(os.Args[2:])
		if err := runUpdate(*check); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}

	case "version", "-v", "--version":
		fmt.Println("lclean " + version)

	case "help", "-h", "--help":
		usage()

	default:
		fmt.Fprintf(os.Stderr, "未知命令：%s\n\n", os.Args[1])
		usage()
		os.Exit(1)
	}
}
