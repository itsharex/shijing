package core

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

// 测试用的阈值：40x20，宽高比 > 1.1 才合格。
const tw, th = 40, 20

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
}

var quiet = Reporter{}

func collect(lines *[]string) Logf {
	return func(f string, a ...any) { *lines = append(*lines, fmt.Sprintf(f, a...)) }
}

func TestCheckImageResolution(t *testing.T) {
	d := t.TempDir()
	cases := []struct {
		name string
		w, h int
		want bool
	}{
		{"landscape.png", 80, 40, true},
		{"exact.png", 40, 20, true},
		{"portrait.png", 40, 80, false},
		{"square.png", 60, 60, false},
		{"nearly-square.png", 55, 50, false}, // 1.1，不大于阈值
		{"small.png", 30, 15, false},
	}
	for _, c := range cases {
		p := filepath.Join(d, c.name)
		writePNG(t, p, c.w, c.h)
		if got := CheckImageResolution(p, tw, th); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	// bmp / tiff 解码器已注册
	img := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for name, enc := range map[string]func(*os.File) error{
		"a.bmp":  func(f *os.File) error { return bmp.Encode(f, img) },
		"a.tiff": func(f *os.File) error { return tiff.Encode(f, img, nil) },
	} {
		p := filepath.Join(d, name)
		f, _ := os.Create(p)
		if err := enc(f); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if !CheckImageResolution(p, tw, th) {
			t.Errorf("%s 应该能读出分辨率", name)
		}
	}
	bad := filepath.Join(d, "broken.jpg")
	os.WriteFile(bad, []byte("not an image"), 0o644)
	if CheckImageResolution(bad, tw, th) {
		t.Error("损坏的图片应视为不合格")
	}
	if !IsValidImage("X.JPEG") || IsValidImage("a.heic") || IsValidImage("a.txt") {
		t.Error("扩展名判断不对")
	}
}

func TestSortImagesDeletesAndLogs(t *testing.T) {
	src := t.TempDir()
	data := t.TempDir()
	good := filepath.Join(src, "a", "good.png")
	bad := filepath.Join(src, "a", "bad.png")
	writePNG(t, good, 80, 40)
	writePNG(t, bad, 40, 80)
	os.WriteFile(filepath.Join(src, "a", "note.txt"), []byte("x"), 0o644)
	paths := PathsIn(data)

	// 模拟运行不删
	SortImages(SortOptions{Sources: []string{src}, MinWidth: tw, MinHeight: th}, quiet)
	if !exists(bad) {
		t.Fatal("模拟运行不应删除文件")
	}

	SortImages(SortOptions{Sources: []string{src}, MinWidth: tw, MinHeight: th, Delete: true,
		StateFile: paths.StateFile, DeleteLog: paths.DeleteLog}, quiet)
	if exists(bad) || !exists(good) || !exists(filepath.Join(src, "a", "note.txt")) {
		t.Fatal("应只删除不合格的图片")
	}
	log, _ := os.ReadFile(paths.DeleteLog)
	if !strings.Contains(string(log), bad) || !strings.Contains(string(log), "40x20") {
		t.Errorf("删除日志内容不对: %q", log)
	}
}

func TestSortImagesIncremental(t *testing.T) {
	src := t.TempDir()
	paths := PathsIn(t.TempDir())
	dir := filepath.Join(src, "set")
	writePNG(t, filepath.Join(dir, "good.png"), 80, 40)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(dir, "good.png"), old, old)

	run := func(minW int) []string {
		var lines []string
		SortImages(SortOptions{Sources: []string{src}, MinWidth: minW, MinHeight: th,
			Incremental: true, StateFile: paths.StateFile}, Reporter{Log: collect(&lines)})
		return lines
	}
	skippedIn := func(lines []string) bool {
		for _, l := range lines {
			if strings.Contains(l, "已跳过") {
				return true
			}
		}
		return false
	}

	if skippedIn(run(tw)) {
		t.Fatal("第一次运行不应跳过")
	}
	if !skippedIn(run(tw)) {
		t.Fatal("没有变化的目录第二次应跳过")
	}
	// AppleDouble 影子文件、NAS 索引目录不算变化（坑 7）
	os.WriteFile(filepath.Join(dir, "._good.png"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, "@eaDir", "good.png"), 0o755)
	os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o644)
	if !skippedIn(run(tw)) {
		t.Fatal("噪声文件不应让目录被重新扫描")
	}
	// 新增真实图片要重新扫描
	writePNG(t, filepath.Join(dir, "new.png"), 80, 40)
	if skippedIn(run(tw)) {
		t.Fatal("新增图片后应重新扫描")
	}
	if !skippedIn(run(tw)) {
		t.Fatal("重新扫描后应再次跳过")
	}
	// 阈值变化让缓存失效（坑 10）
	lines := run(tw + 1)
	if skippedIn(lines) {
		t.Fatal("阈值变化后应全量重新检查")
	}
	if !strings.Contains(strings.Join(lines, "\n"), "增量缓存失效") {
		t.Error("阈值变化应提示缓存失效")
	}
	// 判断规则升级（旧版本的状态文件里没有 rules）也让缓存失效
	run(tw)
	os.WriteFile(paths.StateFile, []byte(`{"thresholds":{"min_width":`+fmt.Sprint(tw)+`,"min_height":`+fmt.Sprint(th)+`},"dirs":{"`+dir+`":1}}`), 0o644)
	if lines := run(tw); skippedIn(lines) || !strings.Contains(strings.Join(lines, "\n"), "增量缓存失效") {
		t.Error("判断规则变了应全量重新检查")
	}
}

func TestCopySamplesNoImagesKeepsDest(t *testing.T) {
	dest := t.TempDir()
	keep := filepath.Join(dest, "old.png")
	os.WriteFile(keep, []byte("x"), 0o644)
	_, err := CopySamples(CopyOptions{Sources: []string{filepath.Join(t.TempDir(), "missing")},
		Dest: dest, Mode: "copy", Num: 3}, quiet, nil)
	if !errors.Is(err, ErrNoImages) {
		t.Fatalf("应返回 ErrNoImages，实际 %v", err)
	}
	if !exists(keep) {
		t.Fatal("扫描不到图片时不能清空目标目录")
	}
}

// 叶子文件夹多于采样数时，不同的随机种子要覆盖到不同的文件夹。
func TestSampleBalancedShuffle(t *testing.T) {
	src := t.TempDir()
	for i := range 20 {
		writePNG(t, filepath.Join(src, fmt.Sprintf("f%02d", i), "a.png"), 80, 40)
	}
	pool := scanImages([]string{src}, nil, tw, th, nil, nil)
	if len(pool.grouped) != 20 {
		t.Fatalf("叶子文件夹数 %d", len(pool.grouped))
	}
	union := map[string]bool{}
	sets := map[string]bool{}
	for seed := range uint64(8) {
		sel := pool.sampleBalanced(5, rand.New(rand.NewPCG(seed, seed)))
		if len(sel) != 5 {
			t.Fatalf("应选 5 张，实际 %d", len(sel))
		}
		var key []string
		for _, s := range sel {
			union[filepath.Dir(s.path)] = true
			key = append(key, filepath.Dir(s.path))
		}
		sets[strings.Join(key, ",")] = true
	}
	if len(sets) < 2 || len(union) <= 5 {
		t.Errorf("不同种子覆盖的文件夹应不同：%d 种组合，并集 %d 个", len(sets), len(union))
	}
}

func TestCopySamplesBalancedFillsAndNames(t *testing.T) {
	src := t.TempDir()
	dest := filepath.Join(t.TempDir(), "dest")
	for i := range 3 {
		for j := range 4 {
			writePNG(t, filepath.Join(src, fmt.Sprintf("set%d", i), fmt.Sprintf("p%d.png", j)), 80, 40)
		}
	}
	// 非叶子目录里的图片也参与扁平列表，但不构成叶子分组
	writePNG(t, filepath.Join(src, "top.png"), 80, 40)

	_, err := CopySamples(CopyOptions{Sources: []string{src}, Dest: dest, Mode: "copy", Num: 7,
		BalanceFirst: true}, quiet, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dest)
	if len(entries) != 7 {
		t.Fatalf("应复制 7 张，实际 %d", len(entries))
	}
	folders := map[string]bool{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			t.Errorf("copy 模式应为普通文件: %s", e.Name())
		}
		prefix, _, ok := strings.Cut(e.Name(), "-")
		if !ok || !strings.HasPrefix(prefix, "set") {
			t.Errorf("文件名应以上层目录名为前缀: %s", e.Name())
		}
		folders[prefix] = true
	}
	if len(folders) != 3 {
		t.Errorf("平衡采样应覆盖全部 3 个叶子文件夹，实际 %d", len(folders))
	}
}

func TestCopySamplesSymlinkAndFilterSources(t *testing.T) {
	root := t.TempDir()
	filterSrc := filepath.Join(root, "filtered")
	sampleOnly := filepath.Join(root, "fav")
	writePNG(t, filepath.Join(filterSrc, "a", "ok.png"), 80, 40)
	writePNG(t, filepath.Join(sampleOnly, "b", "ok.png"), 80, 40)
	writePNG(t, filepath.Join(sampleOnly, "b", "portrait.png"), 40, 80)
	dest := filepath.Join(root, "dest")

	_, err := CopySamples(CopyOptions{Sources: []string{filterSrc, sampleOnly}, Dest: dest,
		Mode: "symlink", Num: 10, FilterSources: []string{sampleOnly},
		MinWidth: tw, MinHeight: th}, quiet, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dest)
	if len(entries) != 2 {
		t.Fatalf("仅采样目录里的竖屏图应被过滤，实际 %d 张", len(entries))
	}
	for _, e := range entries {
		link := filepath.Join(dest, e.Name())
		target, err := os.Readlink(link)
		if err != nil || filepath.IsAbs(target) {
			t.Errorf("应为相对路径软链接: %s -> %q (%v)", e.Name(), target, err)
		}
		if !exists(link) {
			t.Errorf("软链接指向的文件应存在: %s", e.Name())
		}
	}
}

func TestArchiveHardLinkWithTranslation(t *testing.T) {
	// smb/ 与 nfs/ 模拟同一份数据的两个挂载点：采样走 smb，归档链接换算到 nfs
	root := t.TempDir()
	smb := filepath.Join(root, "smb")
	nfs := filepath.Join(root, "nfs")
	writePNG(t, filepath.Join(smb, "lib", "set", "a.png"), 80, 40)
	writePNG(t, filepath.Join(nfs, "lib", "set", "a.png"), 80, 40)
	// 归档目录里的旧内容应被清空，但目录本身保留
	archive := filepath.Join(nfs, DefaultArchiveSubdir)
	writePNG(t, filepath.Join(archive, "stale.png"), 80, 40)
	before, _ := os.Stat(archive)

	_, err := CopySamples(CopyOptions{Sources: []string{filepath.Join(smb, "lib")},
		Dest: filepath.Join(root, "dest"), Mode: "copy", Num: 1,
		ArchiveEnabled: true, ArchiveSMBRoot: smb, ArchiveNFSRoot: nfs}, quiet, nil)
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(archive, "stale.png")) {
		t.Error("归档目录旧内容应被清空")
	}
	after, _ := os.Stat(archive)
	if !os.SameFile(before, after) {
		t.Error("归档目录本身不应被删除重建")
	}
	linked, err := os.Stat(filepath.Join(archive, "set-a.png"))
	if err != nil {
		t.Fatal(err)
	}
	nfsSrc, _ := os.Stat(filepath.Join(nfs, "lib", "set", "a.png"))
	if !os.SameFile(linked, nfsSrc) {
		t.Error("归档应是指向 NFS 路径源文件的硬链接")
	}
}

func TestTranslateSourceForArchive(t *testing.T) {
	root := t.TempDir()
	smb := filepath.Join(root, "smb")
	os.MkdirAll(filepath.Join(smb, "x"), 0o755)
	if got := translateSourceForArchive(filepath.Join(smb, "x", "a.png"), smb, "/nfs"); got != "/nfs/x/a.png" {
		t.Errorf("got %s", got)
	}
	other := filepath.Join(root, "smb2", "a.png")
	if got := translateSourceForArchive(other, smb, "/nfs"); got != other {
		t.Errorf("不在 SMB 根路径下应原样返回，got %s", got)
	}
	if got := translateSourceForArchive("/a/b.png", "", "/nfs"); got != "/a/b.png" {
		t.Errorf("未配置时应原样返回，got %s", got)
	}
}

func TestGenerateFilenameConflicts(t *testing.T) {
	dest := t.TempDir()
	src := "/lib/set/a.png"
	first := generateFilename(src, dest, nil)
	os.WriteFile(first, nil, 0o644)
	second := generateFilename(src, dest, nil)
	os.Symlink("/nonexistent", second) // 断掉的软链接也算占用
	third := generateFilename(src, dest, nil)
	if filepath.Base(first) != "set-a.png" || filepath.Base(second) != "set-a_1.png" || filepath.Base(third) != "set-a_2.png" {
		t.Errorf("got %s %s %s", first, second, third)
	}
}

func TestLoadConfigMergesDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"sample_count": 12, "archive_enabled": true}`), 0o644)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SampleCount != 12 || !cfg.ArchiveEnabled || cfg.MinWidth != DefaultMinWidth || cfg.Mode != "copy" || !cfg.BalanceFirst {
		t.Errorf("默认值合并不对: %+v", cfg)
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "none.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("缺失文件应返回 ErrNotExist: %v", err)
	}
	// 保存再读取后字段与值保持一致
	out := filepath.Join(t.TempDir(), "c.json")
	if err := SaveConfig(out, cfg); err != nil {
		t.Fatal(err)
	}
	back, err := LoadConfig(out)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(back) != fmt.Sprint(cfg) {
		t.Error("保存再读取后配置应一致")
	}
	home, _ := os.UserHomeDir()
	if ExpandUser("~/x") != filepath.Join(home, "x") || ExpandUser("/a/~") != "/a/~" {
		t.Error("ExpandUser 不对")
	}
	expCfg := Config{
		FilterAndSampleDirs: []string{"~/Pictures/Filter", "/abs/dir"},
		SampleOnlyDirs:      []string{"~/Pictures/Sample"},
		DestDir:             "~/Pictures/Dest",
	}
	exp := expCfg.expanded()
	if exp.FilterAndSampleDirs[0] != filepath.Join(home, "Pictures/Filter") ||
		exp.FilterAndSampleDirs[1] != "/abs/dir" ||
		exp.SampleOnlyDirs[0] != filepath.Join(home, "Pictures/Sample") ||
		exp.DestDir != filepath.Join(home, "Pictures/Dest") {
		t.Fatalf("Config.expanded 未正确展开源目录: %+v", exp)
	}
	if expCfg.FilterAndSampleDirs[0] != "~/Pictures/Filter" {
		t.Fatal("Config.expanded 不应修改原切片")
	}
}

func TestMigrateDataDir(t *testing.T) {
	root := t.TempDir()
	oldDir, newDir := filepath.Join(root, "old"), filepath.Join(root, "new")
	if moved, err := MigrateDataDir(oldDir, newDir); moved || err != nil {
		t.Fatalf("旧目录不存在时不应迁移: %v %v", moved, err)
	}
	os.MkdirAll(oldDir, 0o755)
	os.WriteFile(filepath.Join(oldDir, "config.json"), []byte("{}"), 0o644)
	if moved, err := MigrateDataDir(oldDir, newDir); !moved || err != nil {
		t.Fatalf("应迁移: %v %v", moved, err)
	}
	if !exists(filepath.Join(newDir, "config.json")) || exists(oldDir) {
		t.Fatal("迁移后文件应在新目录")
	}
	os.MkdirAll(oldDir, 0o755)
	if moved, _ := MigrateDataDir(oldDir, newDir); moved {
		t.Fatal("新目录已存在时不应覆盖")
	}
}

func TestRunPipelineEndToEnd(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	fav := filepath.Join(root, "fav")
	writePNG(t, filepath.Join(lib, "s1", "good.png"), 80, 40)
	writePNG(t, filepath.Join(lib, "s1", "bad.png"), 30, 60)
	writePNG(t, filepath.Join(fav, "s2", "good.png"), 80, 40)
	refreshed := 0
	stubRefresh(t, func() error { refreshed++; return nil })

	cfg := Defaults()
	cfg.FilterAndSampleDirs = []string{lib}
	cfg.SampleOnlyDirs = []string{fav}
	cfg.DestDir = filepath.Join(root, "dest")
	cfg.MinWidth, cfg.MinHeight = tw, th
	var lines []string
	stages := map[Stage]bool{}
	copyDone, copyTotal := 0, 0
	rep := Reporter{Log: collect(&lines), Progress: func(s Stage, done, total int) {
		stages[s] = true
		if s == StageCopy {
			copyDone, copyTotal = done, total
		}
	}}
	sum, err := RunPipeline(cfg, PathsIn(filepath.Join(root, "data")), rep, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stages) != 4 || copyDone != 2 || copyTotal != 2 {
		t.Errorf("进度上报不完整: stages=%v copy=%d/%d", stages, copyDone, copyTotal)
	}
	if sum.Sort.Deleted != 1 || sum.Sort.Rejected != 1 || sum.Copy.Copied != 2 || sum.Copy.Selected != 2 ||
		sum.Copy.Failed != 0 || !sum.WallpaperRefreshed || refreshed != 1 || sum.Elapsed <= 0 {
		t.Errorf("运行结果不对: %+v", sum)
	}
	if exists(filepath.Join(lib, "s1", "bad.png")) {
		t.Error("筛选步骤应删除不合格图片")
	}
	if entries, _ := os.ReadDir(cfg.DestDir); len(entries) != 2 {
		t.Errorf("目标目录应有 2 张，实际 %d", len(entries))
	}
	if lines[len(lines)-1] != "✅ 所有操作完成 - 壁纸已更新" {
		t.Errorf("最后一行: %q", lines[len(lines)-1])
	}
}

// 复制是并发的：同一批里两张"上层目录名-文件名"相同的图片必须分到不同的目标名，
// 不能都看磁盘上还不存在而写到同一个文件。
func TestCopySamplesSameNameInOneBatch(t *testing.T) {
	root := t.TempDir()
	var sources []string
	for _, lib := range []string{"libA", "libB", "libC"} {
		src := filepath.Join(root, lib)
		writePNG(t, filepath.Join(src, "set", "a.png"), 80, 40)
		sources = append(sources, src)
	}
	dest := filepath.Join(root, "dest")
	res, err := CopySamples(CopyOptions{Sources: sources, Dest: dest, Mode: "copy", Num: 3}, quiet, rand.New(rand.NewPCG(1, 1)))
	if err != nil || res.Copied != 3 || res.Failed != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	entries, _ := os.ReadDir(dest)
	if len(entries) != 3 {
		t.Fatalf("目标目录应有 3 个文件，got %d", len(entries))
	}
}

// 分辨率检查改成并发后，扫描结果的顺序和过滤结果必须和串行时一致。
func TestScanImagesKeepsOrderWithParallelChecks(t *testing.T) {
	root := t.TempDir()
	var want []string
	for i := range 40 {
		p := filepath.Join(root, fmt.Sprintf("d%02d", i%5), fmt.Sprintf("img%02d.png", i))
		if i%3 == 0 {
			writePNG(t, p, 40, 80) // 竖屏，应被过滤
			continue
		}
		writePNG(t, p, 80, 40)
	}
	walk(root, func(dir string, _, files []string) {
		for _, f := range files {
			p := filepath.Join(dir, f)
			if CheckImageResolution(p, tw, th) {
				want = append(want, p)
			}
		}
	})
	pool := scanImages([]string{root}, map[string]bool{resolvePath(root): true}, tw, th, nil, nil)
	var got []string
	for _, img := range pool.all {
		got = append(got, img.path)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("顺序或内容不一致:\ngot  %v\nwant %v", got, want)
	}
	if len(pool.grouped) != 5 || len(pool.leafOrder) != 5 {
		t.Fatalf("应有 5 个叶子文件夹，got %d / %d", len(pool.grouped), len(pool.leafOrder))
	}
}

// 停止：筛选到一半停下时，没检查的文件夹不记入增量状态，壁纸目录原样保留；
// 复制阶段停下时不再开始新的图片。
func TestRunPipelineStop(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	for _, d := range []string{"a", "b", "c"} {
		writePNG(t, filepath.Join(lib, d, "good.png"), 80, 40)
	}
	dest := filepath.Join(root, "dest")
	writePNG(t, filepath.Join(dest, "old.png"), 80, 40)

	cfg := Defaults()
	cfg.FilterAndSampleDirs = []string{lib}
	cfg.DestDir = dest
	cfg.MinWidth, cfg.MinHeight = tw, th
	cfg.RefreshWallpaper = false
	paths := PathsIn(filepath.Join(root, "data"))

	// 第一个文件夹检查完就停
	stop := false
	rep := Reporter{
		Progress: func(s Stage, done, total int) {
			if s == StageFilter && total > 0 && done == 1 {
				stop = true
			}
		},
		Stop: func() bool { return stop },
	}
	sum, err := RunPipeline(cfg, paths, rep, nil)
	if !errors.Is(err, ErrCanceled) || sum.Sort.Dirs != 1 {
		t.Fatalf("应在筛选第一个文件夹后停止: err=%v sort=%+v", err, sum.Sort)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 1 {
		t.Errorf("停止后壁纸目录应原样保留，实际 %d 项", len(entries))
	}
	if st := loadState(paths.StateFile); len(st.DirsNano) != 1 {
		t.Errorf("增量状态只应记录检查过的 1 个文件夹: %v", st.DirsNano)
	}

	// 复制第一张之后停（图片数要比并发数多，才看得出"不再开始新的"）
	lib2 := filepath.Join(root, "lib2")
	for i := range 40 {
		writePNG(t, filepath.Join(lib2, fmt.Sprintf("d%02d", i), "good.png"), 80, 40)
	}
	stop = false
	cfg.FilterAndSampleDirs, cfg.SampleOnlyDirs = nil, []string{lib2}
	var mu sync.Mutex
	rep = Reporter{
		Progress: func(s Stage, done, _ int) {
			mu.Lock()
			defer mu.Unlock()
			if s == StageCopy && done == 1 {
				stop = true
			}
		},
		Stop: func() bool { mu.Lock(); defer mu.Unlock(); return stop },
	}
	sum, err = RunPipeline(cfg, paths, rep, nil)
	if !errors.Is(err, ErrCanceled) || sum.Copy.Copied == 0 || sum.Copy.Copied >= 40 {
		t.Fatalf("应在复制中途停止: err=%v copy=%+v", err, sum.Copy)
	}
}

// 并发读目录后回调顺序仍要和串行的先序遍历一致（采样、日志、增量状态都依赖这个顺序）。
func TestWalkOrderMatchesSerial(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"b/y/1.jpg", "b/x/2.jpg", "a/3.jpg", "a/z/q/4.jpg", "c/5.jpg", "6.jpg"} {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, _ error) error {
		if d.IsDir() {
			want = append(want, p)
		}
		return nil
	})
	for range 20 {
		var got []string
		walk(root, func(dir string, _, _ []string) { got = append(got, dir) })
		if !slices.Equal(got, want) {
			t.Fatalf("遍历顺序不对:\n got %v\nwant %v", got, want)
		}
	}
}

// stubRefresh 替换掉重启系统壁纸服务的操作，测试结束后还原。
func stubRefresh(t *testing.T, fn func() error) {
	old := RefreshWallpaper
	RefreshWallpaper = fn
	t.Cleanup(func() { RefreshWallpaper = old })
}

func TestSelectionOverlapBetweenRuns(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	for i := range 4 {
		writePNG(t, filepath.Join(lib, fmt.Sprintf("s%d", i), "a.png"), 80, 40)
	}
	stubRefresh(t, func() error { return nil })
	cfg := Defaults()
	cfg.SampleOnlyDirs = []string{lib}
	cfg.DestDir = filepath.Join(root, "dest")
	cfg.MinWidth, cfg.MinHeight = tw, th
	cfg.SampleCount = 4
	paths := PathsIn(filepath.Join(root, "data"))

	sum, err := RunPipeline(cfg, paths, Reporter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Copy.PrevSelected != 0 || sum.Copy.Repeated != 0 {
		t.Errorf("第一次运行、壁纸文件夹也是空的，没有上一轮可比: %+v", sum.Copy)
	}
	// 图库只有 4 张、每次选 4 张，第二轮必然全部重复
	var lines []string
	sum, err = RunPipeline(cfg, paths, Reporter{Log: collect(&lines)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Copy.PrevSelected != 4 || sum.Copy.Repeated != 4 {
		t.Errorf("第二轮应全部重复: %+v", sum.Copy)
	}
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "重合率 100%") }) {
		t.Errorf("日志里应有重合率: %q", lines)
	}

	if sum.Copy.PrevByName {
		t.Error("有记录时应按原图路径比")
	}

	// 换了壁纸文件夹：记录不适用，按新文件夹里原有的文件名比
	cfg.DestDir = filepath.Join(root, "dest2")
	if sum, err = RunPipeline(cfg, paths, Reporter{}, nil); err != nil || sum.Copy.PrevSelected != 0 {
		t.Errorf("新的空壁纸文件夹没有可比的: %+v %v", sum.Copy, err)
	}

	// 没有记录（比如刚升级），壁纸文件夹里已经有上一轮的图：按文件名比，隐藏文件和非图片不算
	os.Remove(paths.Selection)
	os.WriteFile(filepath.Join(cfg.DestDir, ".DS_Store"), nil, 0o644)
	os.WriteFile(filepath.Join(cfg.DestDir, "notes.txt"), nil, 0o644)
	if sum, err = RunPipeline(cfg, paths, Reporter{}, nil); err != nil {
		t.Fatal(err)
	}
	// 壁纸文件夹里是 s0-a.png…s3-a.png，这一轮还是这 4 张
	if !sum.Copy.PrevByName || sum.Copy.PrevSelected != 4 || sum.Copy.Repeated != 4 {
		t.Errorf("应按文件名比较: %+v", sum.Copy)
	}
	if _, err := os.Stat(paths.Selection); err != nil {
		t.Error("按文件名比完也应写下这一轮的记录")
	}
}

func TestPreferUnseenRotatesWholeLibrary(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	for i := range 8 {
		writePNG(t, filepath.Join(lib, fmt.Sprintf("s%d", i), "a.png"), 80, 40)
	}
	stubRefresh(t, func() error { return nil })
	cfg := Defaults()
	cfg.SampleOnlyDirs = []string{lib}
	cfg.DestDir = filepath.Join(root, "dest")
	cfg.MinWidth, cfg.MinHeight = tw, th
	cfg.SampleCount = 3
	paths := PathsIn(filepath.Join(root, "data"))

	seen := map[string]int{}
	run := func() CopyResult {
		t.Helper()
		sum, err := RunPipeline(cfg, paths, Reporter{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for src := range WallpaperSources(paths.Selection, cfg.DestDir) {
			seen[src]++
		}
		return sum.Copy
	}
	// 8 张、每次 3 张：前两轮 6 张互不重复；第二轮时第一轮选过的 3 个文件夹已轮完
	if c := run(); c.Rotated != 3 || c.NewCycle || c.ExhaustedFolders != 0 {
		t.Errorf("第一轮: %+v", c)
	}
	if c := run(); c.Repeated != 0 || c.Rotated != 6 || c.ExhaustedFolders != 3 {
		t.Errorf("第二轮应全是没换上过的且记下 3 个已轮完文件夹: %+v", c)
	}
	// 第三轮只剩 2 张没换上过：全选上，再补 1 张，开始新一轮（ExhaustedFolders 归零）
	c := run()
	if !c.NewCycle || c.Selected != 3 || c.Rotated != 3 || c.ExhaustedFolders != 0 {
		t.Errorf("第三轮应开始新一轮: %+v", c)
	}
	if len(seen) != 8 {
		t.Errorf("三轮下来应覆盖全部 8 张，实际 %d 张", len(seen))
	}
	if len(c.Sources) != 1 || c.Sources[0].Images != 8 || c.Sources[0].Folders != 8 {
		t.Errorf("目录统计: %+v", c.Sources)
	}
	if c.Bytes <= 0 {
		t.Error("复制模式应统计字节数")
	}

	// 排除名单里的图不再被选中
	var excluded []string
	for i := range 7 {
		excluded = append(excluded, filepath.Join(lib, fmt.Sprintf("s%d", i), "a.png"))
	}
	cfg.Excluded = excluded
	cfg.PreferUnseen = false
	sum, err := RunPipeline(cfg, paths, Reporter{}, nil)
	if err != nil || sum.Copy.Candidates != 1 || sum.Copy.Selected != 1 {
		t.Errorf("排除后只剩 1 张: %+v %v", sum.Copy, err)
	}
}

func TestImageVerdictReasons(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		w, h   int
		prefix string
	}{{80, 40, ""}, {30, 60, "竖屏"}, {50, 48, "接近正方形"}, {30, 15, "分辨率不足"}} {
		p := filepath.Join(dir, fmt.Sprintf("%dx%d.png", c.w, c.h))
		writePNG(t, p, c.w, c.h)
		ok, reason := ImageVerdict(p, tw, th)
		if ok != (c.prefix == "") || !strings.HasPrefix(reason, c.prefix) {
			t.Errorf("%dx%d: ok=%v reason=%q", c.w, c.h, ok, reason)
		}
	}
	if _, reason := ImageVerdict(filepath.Join(dir, "missing.png"), tw, th); reason != "打不开" {
		t.Errorf("不存在的文件: %q", reason)
	}
}

func TestReadDeleteLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deleted.log")
	os.WriteFile(p, []byte("2026-11-01 10:00:00\t(阈值 3840x2160)\t/old/a.jpg\n坏行\n"), 0o644)
	LogDeletion(p, "/new/b.jpg", 3840, 2160, "竖屏 1080×1920")
	// 确认新写入的日志带有 RFC 3339 时区偏移
	raw, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if _, err := time.Parse(time.RFC3339, strings.Split(lines[len(lines)-1], "\t")[0]); err != nil {
		t.Errorf("新写入的删除日志应为 RFC 3339 带时区格式: %q (%v)", lines[len(lines)-1], err)
	}
	recs := ReadDeleteLog(p)
	if len(recs) != 2 || recs[0].Path != "/new/b.jpg" || recs[0].Reason != "竖屏 1080×1920" || recs[1].Path != "/old/a.jpg" || recs[1].Reason != "" {
		t.Errorf("应从新到旧、兼容没有原因的旧格式: %+v", recs)
	}
	LogDeletion(p, "/new/c.jpg", 3840, 2160, ReasonManual)
	// 没有原因的旧日志也是筛选删的
	if f, m := CountDeletions(ReadDeleteLog(p)); f != 2 || m != 1 {
		t.Errorf("应是筛选删除 2、手动删除 1，实际 %d、%d", f, m)
	}

	// 不同时区偏移与乱序行应按绝对时间稳定降序排列
	p2 := filepath.Join(t.TempDir(), "tz.log")
	os.WriteFile(p2, []byte(
		"2026-11-01T12:00:00+08:00\t(阈值 3840x2160)\t/tz/utc04.jpg\t竖屏\n"+
			"2026-11-01T01:00:00-05:00\t(阈值 3840x2160)\t/tz/utc06.jpg\t竖屏\n"+
			"2026-11-01T05:00:00Z\t(阈值 3840x2160)\t/tz/utc05.jpg\t竖屏\n",
	), 0o644)
	tzRecs := ReadDeleteLog(p2)
	if len(tzRecs) != 3 || tzRecs[0].Path != "/tz/utc06.jpg" || tzRecs[1].Path != "/tz/utc05.jpg" || tzRecs[2].Path != "/tz/utc04.jpg" {
		t.Errorf("带时区日志应按真实时间从新到旧排序: %+v", tzRecs)
	}
}

func TestSorterStateDirUnchangedNanoAndLegacy(t *testing.T) {
	nano := int64(1796000000_123456789)
	st := sorterState{
		DirsNano: map[string]int64{"/new": nano},
		Dirs:     map[string]float64{"/legacy": float64(1796000000)},
	}
	if !st.dirUnchanged("/new", nano) {
		t.Error("相同纳秒 mtime 应判定未变化")
	}
	if st.dirUnchanged("/new", nano+1) {
		t.Error("增加 1 纳秒应判定已变化（不能被 float64 截断）")
	}
	if !st.dirUnchanged("/legacy", 1796000000_000000000) {
		t.Error("旧版 float64 状态应向后兼容")
	}
	if st.dirUnchanged("/legacy", 1796000001_000000000) {
		t.Error("旧版目录新增更新后应判定已变化")
	}
}

// 中途停止复制后，last_selection.json 应按本次实际复制成功的图重写，不能残留上一批映射。
func TestCopySamplesCanceledUpdatesSelection(t *testing.T) {
	root := t.TempDir()
	oldSrc := filepath.Join(root, "old", "cat")
	newSrc := filepath.Join(root, "new", "cat")
	dest := filepath.Join(root, "dest")
	selFile := filepath.Join(root, "last_selection.json")
	writePNG(t, filepath.Join(oldSrc, "1.png"), 80, 40)
	// 张数要显著大于 copyWorkers，避免首批并发 worker 一次把全部图片领完导致未触发中途取消。
	const totalNew = copyWorkers*3 + 4
	for i := range totalNew {
		writePNG(t, filepath.Join(newSrc, fmt.Sprintf("%d.png", i)), 80, 40)
	}

	if _, err := CopySamples(CopyOptions{
		Sources: []string{oldSrc}, Dest: dest, Mode: "copy", Num: 1, SelectionFile: selFile,
	}, quiet, rand.New(rand.NewPCG(1, 1))); err != nil {
		t.Fatal(err)
	}
	oldMap := WallpaperSources(selFile, dest)
	if oldMap["cat-1.png"] != filepath.Join(oldSrc, "1.png") {
		t.Fatalf("上一批映射异常: %+v", oldMap)
	}

	var stop atomic.Bool
	rep := Reporter{
		Progress: func(s Stage, done, _ int) {
			if s == StageCopy && done >= 1 {
				stop.Store(true)
			}
		},
		Stop: stop.Load,
	}
	res, err := CopySamples(CopyOptions{
		Sources: []string{newSrc}, Dest: dest, Mode: "copy", Num: totalNew, SelectionFile: selFile,
	}, rep, rand.New(rand.NewPCG(2, 2)))
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("预期 ErrCanceled，实际 %v (copied=%d)", err, res.Copied)
	}
	got := WallpaperSources(selFile, dest)
	for name, src := range got {
		if strings.HasPrefix(src, oldSrc) {
			t.Fatalf("残留了上一批映射: %s -> %s", name, src)
		}
	}
	if len(got) != res.Copied {
		t.Fatalf("映射数 %d 与已复制数 %d 不一致: %+v", len(got), res.Copied, got)
	}
}

// walk 跳过 NAS 噪声目录和 ._* 影子文件；全部图片都在非叶子目录时 BalanceFirst 仍可采样不清空目标目录。
func TestWalkIgnoresNASNoiseAndNonLeafFallback(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib")
	dest := filepath.Join(root, "dest")
	// 噪声目录和影子文件（都是竖图/低清图，不应被扫描、删除或复制）
	writePNG(t, filepath.Join(src, "album", "@eaDir", "thumb.png"), 20, 40)
	writePNG(t, filepath.Join(src, "#recycle", "trash.png"), 20, 40)
	writePNG(t, filepath.Join(src, "album", "._ghost.png"), 20, 40)
	// 真实横屏图片（由于 @eaDir 被跳过，album 依然是叶子目录）
	writePNG(t, filepath.Join(src, "album", "ok.png"), 80, 40)

	sr := SortImages(SortOptions{Sources: []string{src}, MinWidth: tw, MinHeight: th, Delete: true}, quiet)
	if sr.Deleted != 0 || sr.Images != 1 {
		t.Fatalf("不应扫进 @eaDir/#recycle/._*，实际处理 %d 删 %d", sr.Images, sr.Deleted)
	}
	if _, err := os.Stat(filepath.Join(src, "#recycle", "trash.png")); err != nil {
		t.Fatalf("#recycle 里的文件不应被删除: %v", err)
	}

	// 全非叶子目录场景（目录下既有图片也有空子目录）
	nonLeaf := filepath.Join(root, "nonleaf")
	if err := os.MkdirAll(filepath.Join(nonLeaf, "empty_sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(nonLeaf, "top.png"), 80, 40)
	res, err := CopySamples(CopyOptions{
		Sources: []string{nonLeaf}, Dest: dest, Mode: "copy", Num: 2, BalanceFirst: true,
	}, quiet, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Copied != 1 {
		t.Fatalf("非叶子目录兜底失败: copied=%d err=%v", res.Copied, err)
	}
}

// 增量模式下先模拟运行记录 mtime，后续开启真删不能跳过仍含不合格图的目录。
func TestSortImagesIncrementalDryRunThenDelete(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib")
	stateFile := filepath.Join(root, "state.json")
	bad := filepath.Join(src, "a", "portrait.png")
	good := filepath.Join(src, "a", "wide.png")
	writePNG(t, bad, 30, 60)
	writePNG(t, good, 80, 40)

	dry := SortImages(SortOptions{
		Sources: []string{src}, MinWidth: tw, MinHeight: th, Delete: false, Incremental: true, StateFile: stateFile,
	}, quiet)
	if dry.Rejected != 1 || dry.Deleted != 0 {
		t.Fatalf("模拟运行结果异常: %+v", dry)
	}

	real := SortImages(SortOptions{
		Sources: []string{src}, MinWidth: tw, MinHeight: th, Delete: true, Incremental: true, StateFile: stateFile,
	}, quiet)
	if real.Skipped != 0 || real.Deleted != 1 {
		t.Fatalf("模拟后开真删不应跳过含不合格图的目录: %+v", real)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("不合格原图应被删除: %v", err)
	}
	if _, err := os.Stat(good); err != nil {
		t.Fatalf("合格原图应保留: %v", err)
	}
}

// 扫描阶段响应停止信号：立即中止遍历并返回 ErrCanceled，且不清空现有壁纸目录。
func TestCopySamplesCancelsDuringScan(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dest := filepath.Join(root, "dest")
	for i := range 20 {
		writePNG(t, filepath.Join(src, fmt.Sprintf("d%02d", i), "a.png"), 80, 40)
	}
	existing := filepath.Join(dest, "keep.png")
	writePNG(t, existing, 80, 40)

	var stopped atomic.Bool
	rep := Reporter{
		Progress: func(stage Stage, done, _ int) {
			if stage == StageScan && done >= 2 {
				stopped.Store(true)
			}
		},
		Stop: stopped.Load,
	}
	_, err := CopySamples(CopyOptions{
		Sources: []string{src}, Dest: dest, Num: 5, Mode: "copy", MinWidth: tw, MinHeight: th,
	}, rep, nil)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("扫描阶段停止应返回 ErrCanceled，实际 %v", err)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("扫描阶段取消不应清空现有壁纸目录: %v", err)
	}
}

// 平衡采样从非叶子目录补足时，叶子文件夹覆盖率日志不应超过 100%。
func TestBalanceCoverageCountsOnlyLeafDirs(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib")
	dest := filepath.Join(root, "dest")
	// 根目录（非叶子，因为含 sub）有一张图，叶子目录 sub 有一张图
	writePNG(t, filepath.Join(src, "top.png"), 80, 40)
	writePNG(t, filepath.Join(src, "sub", "leaf.png"), 80, 40)

	var logs []string
	rep := Reporter{Log: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }}
	res, err := CopySamples(CopyOptions{
		Sources: []string{src}, Dest: dest, Mode: "copy", Num: 2, BalanceFirst: true,
	}, rep, rand.New(rand.NewPCG(3, 4)))
	if err != nil || res.Copied != 2 {
		t.Fatalf("应同时选中叶子与非叶子共 2 张: copied=%d err=%v", res.Copied, err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "叶子文件夹覆盖率: 1/1 (100.0%)") {
		t.Fatalf("叶子覆盖率应只计叶子目录（1/1 100.0%%），实际日志:\n%s", joined)
	}
}

// 大小写仅不同的同名目标在大小写不敏感文件系统上不得分配同一路径。
func TestGenerateFilenameCaseInsensitiveDedup(t *testing.T) {
	dest := t.TempDir()
	taken := map[string]bool{}
	a := generateFilename("/lib/A/Photos/01.jpg", dest, taken)
	b := generateFilename("/lib/B/Photos/01.JPG", dest, taken)
	if strings.EqualFold(a, b) {
		t.Fatalf("仅大小写不同的目标路径应当去重避让: a=%q b=%q", a, b)
	}
}

// 非法归档子目录名（. / .. / 含路径分隔符）必须拒绝，不得清空归档父目录。
func TestCopySamplesRejectsInvalidArchiveSubdir(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib")
	dest := filepath.Join(root, "dest")
	writePNG(t, filepath.Join(src, "a.png"), 80, 40)
	keep := filepath.Join(src, "keep.txt")
	if err := os.WriteFile(keep, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{".", "..", "a/b", `a\b`} {
		_, err := CopySamples(CopyOptions{
			Sources:           []string{src},
			Dest:              dest,
			Mode:              "copy",
			Num:               1,
			ArchiveEnabled:    true,
			ArchiveSubdirName: bad,
		}, Reporter{}, nil)
		if err == nil {
			t.Fatalf("非法归档子目录名 %q 应当返回错误", bad)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("归档父目录内容不应被删除: %v", err)
	}
}

// linkDir 含跨层级符号链接时，relSymlink 仍应生成可解析的有效相对软链接。
func TestRelSymlinkAcrossSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	realDest := filepath.Join(root, "a", "b", "dest")
	if err := os.MkdirAll(realDest, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasDest := filepath.Join(root, "dest-link")
	if err := os.Symlink(realDest, aliasDest); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "src.png")
	writePNG(t, src, 40, 20)

	linkPath := filepath.Join(aliasDest, "out.png")
	if err := relSymlink(src, aliasDest, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linkPath); err != nil {
		t.Fatalf("跨层级符号链接目录生成的软链接不应悬空: %v", err)
	}
}

// 「仅采样目录」启用增量缓存后，目录未变动时复用分辨率结果；文件变动或阈值变化时自动失效。
func TestCopySamplesFilterCache(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "sample-only")
	dest := filepath.Join(root, "dest")
	stateFile := filepath.Join(root, "state.json")
	good := filepath.Join(src, "album", "good.png")
	bad := filepath.Join(src, "album", "bad.png")
	writePNG(t, good, 80, 40)
	writePNG(t, bad, 20, 40) // 竖屏不合格

	var logs []string
	rep := Reporter{Log: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }}
	opts := CopyOptions{
		Sources:       []string{src},
		FilterSources: []string{src},
		Dest:          dest,
		Mode:          "copy",
		Num:           5,
		MinWidth:      tw,
		MinHeight:     th,
		StateFile:     stateFile,
		Incremental:   true,
	}

	// 第一次：冷缓存，检查并写入 SampleCache
	res, err := CopySamples(opts, rep, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Candidates != 1 || res.Copied != 1 {
		t.Fatalf("首次应仅选出 1 张合格图，实际 candidates=%d copied=%d", res.Candidates, res.Copied)
	}
	st := loadState(stateFile)
	if len(st.SampleCache) != 1 {
		t.Fatalf("期望写入 1 条 SampleCache，实际 %d", len(st.SampleCache))
	}

	// 第二次：目录未变，命中缓存
	logs = nil
	res, err = CopySamples(opts, rep, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Candidates != 1 {
		t.Fatalf("缓存命中时仍应过滤掉不合格图，实际 candidates=%d", res.Candidates)
	}
	if !slices.ContainsFunc(logs, func(s string) bool { return strings.Contains(s, "仅采样目录缓存命中 1/1") }) {
		t.Fatalf("期望日志包含缓存命中提示，实际日志: %v", logs)
	}

	// 修改 bad.png 为合格横屏图，签名变化后应失效并重新检查
	writePNG(t, bad, 100, 40)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(bad, future, future)
	logs = nil
	res, err = CopySamples(opts, rep, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Candidates != 2 {
		t.Fatalf("文件更新后缓存应失效并识别出 2 张合格图，实际 candidates=%d", res.Candidates)
	}
	if slices.ContainsFunc(logs, func(s string) bool { return strings.Contains(s, "仅采样目录缓存命中") }) {
		t.Fatalf("文件更新后不应命中旧缓存，实际日志: %v", logs)
	}

	// 提高阈值，缓存整体失效
	opts.MinWidth = 90
	logs = nil
	res, err = CopySamples(opts, rep, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Candidates != 1 {
		t.Fatalf("阈值提高到 90 后应只剩 1 张合格图，实际 candidates=%d", res.Candidates)
	}
}

// 换一批时，新旧两批重合且内容未变的壁纸应原地保留，原图更新后则重新复制。
func TestCopySamplesReuseExisting(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib")
	dest := filepath.Join(root, "dest")
	selFile := filepath.Join(root, "selection.json")
	a := filepath.Join(src, "set", "a.png")
	b := filepath.Join(src, "set", "b.png")
	writePNG(t, a, 80, 40)
	writePNG(t, b, 80, 40)

	var logs []string
	rep := Reporter{Log: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }}
	opts := CopyOptions{
		Sources:       []string{src},
		Dest:          dest,
		Mode:          "copy",
		Num:           2,
		SelectionFile: selFile,
	}

	// 第一批：全部复制
	res, err := CopySamples(opts, rep, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 2 {
		t.Fatalf("首次应复制 2 张，实际 %d", res.Copied)
	}
	dstA := filepath.Join(dest, "set-a.png")
	dstB := filepath.Join(dest, "set-b.png")
	infoA1, err := os.Stat(dstA)
	if err != nil {
		t.Fatal(err)
	}
	infoB1, err := os.Stat(dstB)
	if err != nil {
		t.Fatal(err)
	}

	// 第二批：同样选中 a、b，内容未变 -> 全部原地复用，inode 不变
	logs = nil
	res, err = CopySamples(opts, rep, rand.New(rand.NewPCG(3, 4)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 2 {
		t.Fatalf("复用后成功数仍应为 2，实际 %d", res.Copied)
	}
	infoA2, _ := os.Stat(dstA)
	infoB2, _ := os.Stat(dstB)
	if !os.SameFile(infoA1, infoA2) || !os.SameFile(infoB1, infoB2) {
		t.Fatalf("未变动的重合壁纸应原地保留，不应删了重拷")
	}
	if !slices.ContainsFunc(logs, func(s string) bool { return strings.Contains(s, "原地保留 2 张重合壁纸") }) {
		t.Fatalf("期望日志提示原地保留，实际日志: %v", logs)
	}

	// 修改原图 b 的内容与 mtime -> a 复用，b 重新复制
	writePNG(t, b, 120, 60)
	future := time.Now().Add(3 * time.Second)
	_ = os.Chtimes(b, future, future)
	res, err = CopySamples(opts, rep, rand.New(rand.NewPCG(5, 6)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 2 {
		t.Fatalf("部分复用后成功数应为 2，实际 %d", res.Copied)
	}
	infoA3, _ := os.Stat(dstA)
	infoB3, _ := os.Stat(dstB)
	if !os.SameFile(infoA1, infoA3) {
		t.Fatalf("未变动的 a 应继续原地保留")
	}
	if os.SameFile(infoB1, infoB3) || infoB3.Size() == infoB1.Size() {
		t.Fatalf("已修改的 b 应重新复制而不是继续复用旧文件")
	}
}

// 嵌套在「筛选 + 采样」目录里的「仅采样」子目录不得在筛选阶段被删原图，且不能被重复采样。
func TestRunPipelineNestedSampleOnlyProtected(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	fav := filepath.Join(lib, "fav")
	dest := filepath.Join(root, "dest")
	dataDir := filepath.Join(root, "data")

	libBad := filepath.Join(lib, "bad.png")
	libGood := filepath.Join(lib, "good.png")
	favBad := filepath.Join(fav, "fav_bad.png")
	favGood := filepath.Join(fav, "fav_good.png")
	writePNG(t, libBad, 20, 40)  // 竖屏：应删
	writePNG(t, libGood, 80, 40) // 合格
	writePNG(t, favBad, 20, 40)  // 竖屏但在仅采样目录：必须保留原图，采样跳过
	writePNG(t, favGood, 80, 40) // 合格：只应进入候选池一次

	cfg := Defaults()
	cfg.FilterAndSampleDirs = []string{lib}
	cfg.SampleOnlyDirs = []string{fav}
	cfg.DestDir = dest
	cfg.SampleCount = 10
	cfg.MinWidth = tw
	cfg.MinHeight = th
	cfg.DeleteDuringFilter = true
	cfg.RefreshWallpaper = false
	cfg.Incremental = false

	sum, err := RunPipeline(cfg, PathsIn(dataDir), quiet, nil)
	if err != nil {
		t.Fatalf("RunPipeline 失败: %v", err)
	}
	if _, err := os.Stat(libBad); !os.IsNotExist(err) {
		t.Fatalf("父筛选目录的不合格原图应被删除: %v", err)
	}
	if _, err := os.Stat(favBad); err != nil {
		t.Fatalf("嵌套仅采样目录的不合格原图绝不能被删除: %v", err)
	}
	if sum.Copy.Candidates != 2 || sum.Copy.Copied != 2 {
		t.Fatalf("候选与复制数应各为 2（不能重复采样 fav），实际 candidates=%d copied=%d", sum.Copy.Candidates, sum.Copy.Copied)
	}
}

// 同一目录同时出现在筛选和仅采样列表时，按仅采样处理（不删原图、不重复采样）。
func TestRunPipelineSameDirInBothTreatedAsSampleOnly(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	dest := filepath.Join(root, "dest")
	dataDir := filepath.Join(root, "data")

	bad := filepath.Join(lib, "bad.png")
	good := filepath.Join(lib, "good.png")
	writePNG(t, bad, 20, 40)
	writePNG(t, good, 80, 40)

	cfg := Defaults()
	cfg.FilterAndSampleDirs = []string{lib}
	cfg.SampleOnlyDirs = []string{lib}
	cfg.DestDir = dest
	cfg.SampleCount = 10
	cfg.MinWidth = tw
	cfg.MinHeight = th
	cfg.DeleteDuringFilter = true
	cfg.RefreshWallpaper = false
	cfg.Incremental = false

	sum, err := RunPipeline(cfg, PathsIn(dataDir), quiet, nil)
	if err != nil {
		t.Fatalf("RunPipeline 失败: %v", err)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatalf("同目录同时在两边时必须按仅采样保护，不能删除原图: %v", err)
	}
	if sum.Copy.Candidates != 1 || sum.Copy.Copied != 1 {
		t.Fatalf("应只采样一次，实际 candidates=%d copied=%d", sum.Copy.Candidates, sum.Copy.Copied)
	}
}

func TestRunPendingWithTimeoutNormalAndVolumeKey(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.jpg")
	if err := os.WriteFile(f1, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(f1)
	res := RunPendingWithTimeout([]PendingDelete{
		{Path: f1, Size: info.Size(), ModTime: info.ModTime()},
		{Path: filepath.Join(dir, "missing.jpg")},
	}, nil, nil, time.Second)
	if len(res.Deleted) != 1 || res.Deleted[0].Path != f1 {
		t.Fatalf("应删除 f1: %+v", res)
	}
	if len(res.Gone) != 1 {
		t.Fatalf("不存在的文件应记入 Gone: %+v", res)
	}
	if got := pendingVolumeKey("/Volumes/Media0/a/b.jpg"); got != "/Volumes/Media0" {
		t.Errorf("pendingVolumeKey = %q, want /Volumes/Media0", got)
	}
}

// 超过并发阈值（16 个文件）的单目录增量扫描应通过并行 lstat 准确聚合最新 mtime。
func TestSortImagesIncrementalParallelLstatLargeDir(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "big")
	stateFile := filepath.Join(root, "state.json")
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	var lastFile string
	for i := range 32 {
		p := filepath.Join(lib, fmt.Sprintf("img_%02d.png", i))
		writePNG(t, p, 80, 40)
		mt := base.Add(time.Duration(i) * time.Second)
		_ = os.Chtimes(p, mt, mt)
		lastFile = p
	}

	r1 := SortImages(SortOptions{Sources: []string{lib}, MinWidth: tw, MinHeight: th, Incremental: true, StateFile: stateFile}, quiet)
	if r1.Images != 32 || r1.Skipped != 0 {
		t.Fatalf("首次扫描应检查 32 张: %+v", r1)
	}
	r2 := SortImages(SortOptions{Sources: []string{lib}, MinWidth: tw, MinHeight: th, Incremental: true, StateFile: stateFile}, quiet)
	if r2.Skipped != 1 {
		t.Fatalf("未改动时第二次扫描应跳过: %+v", r2)
	}
	newer := base.Add(5 * time.Minute)
	_ = os.Chtimes(lastFile, newer, newer)
	r3 := SortImages(SortOptions{Sources: []string{lib}, MinWidth: tw, MinHeight: th, Incremental: true, StateFile: stateFile}, quiet)
	if r3.Skipped != 0 || r3.Images != 32 {
		t.Fatalf("单个文件 mtime 更新后应重新检查: %+v", r3)
	}
}



