package render

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

type row struct {
	key, value string
	ratio      float64
	tint       color.RGBA
}

var ink = color.RGBA{232, 240, 251, 255}
var subdued = color.RGBA{166, 184, 206, 255}
var aqua = color.RGBA{62, 215, 200, 255}
var pink = color.RGBA{235, 118, 163, 255}

func fill(c *image.RGBA, b image.Rectangle, col color.Color) {
	draw.Draw(c, b, &image.Uniform{C: col}, image.Point{}, draw.Src)
}

func (s *Service) loadFont() *opentype.Font {
	paths := []string{s.cfg.FontPath, os.Getenv("MAIMAIDX_FONT_PATH"), filepath.Join(s.cfg.StaticDir, "fonts", "NotoSansCJKsc-Regular.otf"), "/System/Library/Fonts/PingFang.ttc", "/System/Library/Fonts/Supplemental/Songti.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc", "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, e := os.Stat(p); e != nil || !st.Mode().IsRegular() || st.Size() > 128<<20 {
			continue
		}
		b, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		var f *opentype.Font
		f, e = opentype.Parse(b)
		if e != nil {
			c, e := opentype.ParseCollection(b)
			if e == nil {
				f, e = c.Font(0)
			}
			if e != nil || f == nil {
				continue
			}
		}
		return f
	}
	return nil
}

func (s *Service) face(size float64) font.Face {
	s.fontOnce.Do(func() { s.fontData = s.loadFont() })
	if s.fontData != nil {
		f, e := opentype.NewFace(s.fontData, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
		if e == nil {
			return f
		}
	}
	return basicfont.Face7x13
}

func label(c *image.RGBA, face font.Face, col color.Color, x, y, width int, s string) {
	s = strings.Map(func(r rune) rune {
		if r < 32 {
			return ' '
		}
		return r
	}, s)
	d := font.Drawer{Dst: c, Src: image.NewUniform(col), Face: face, Dot: fixed.P(x, y)}
	if d.MeasureString(s).Ceil() > width {
		var b strings.Builder
		for _, r := range s {
			if d.MeasureString(b.String()+string(r)+"…").Ceil() > width {
				break
			}
			b.WriteRune(r)
		}
		s = b.String() + "…"
	}
	d.DrawString(s)
}
func (s *Service) image(title, note string, rows []row, cover image.Image, accent color.RGBA) (fields, error) {
	if len(rows) > 80 {
		rows = rows[:80]
	}
	const width = 1060
	height := max(260, 150+len(rows)*44)
	c := image.NewRGBA(image.Rect(0, 0, width, height))
	fill(c, c.Bounds(), color.RGBA{18, 27, 43, 255})
	fill(c, image.Rect(0, 0, width, 8), accent)
	h, body := s.face(31), s.face(19)
	if closer, ok := h.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	if closer, ok := body.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	if cover != nil {
		xdraw.CatmullRom.Scale(c, image.Rect(width-133, 21, width-27, 127), cover, cover.Bounds(), draw.Over, nil)
	}
	label(c, h, ink, 32, 65, coverWidth(cover, 940), title)
	label(c, body, subdued, 34, 105, coverWidth(cover, 940), note)
	for i, r := range rows {
		y := 130 + i*44
		bg := color.RGBA{30, 43, 65, 255}
		if i%2 == 1 {
			bg = color.RGBA{24, 36, 56, 255}
		}
		fill(c, image.Rect(24, y, width-24, y+40), bg)
		tint := r.tint
		if tint.A == 0 {
			tint = accent
		}
		if r.ratio > 0 {
			n := int(min(1, r.ratio) * 450)
			fill(c, image.Rect(555, y+32, 555+n, y+36), tint)
		}
		label(c, body, ink, 37, y+27, 506, r.key)
		label(c, body, tint, 555, y+27, 445, r.value)
	}
	return s.savePNG(c)
}
func (s *Service) savePNG(c image.Image) (fields, error) {
	dir := s.cfg.OutputDir
	if dir == "" {
		dir = filepath.Join("state", "images")
	}
	out, e := filepath.Abs(dir)
	if e != nil {
		return nil, errors.New("无效的绘图输出目录")
	}
	if e = os.MkdirAll(out, 0700); e != nil {
		return nil, errors.New("无法创建绘图输出目录")
	}
	f, e := os.CreateTemp(out, ".maimai-*.tmp")
	if e != nil {
		return nil, errors.New("无法创建绘图文件")
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	e = png.Encode(f, c)
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return nil, errors.New("PNG 写入失败")
	}
	p := strings.TrimSuffix(tmp, ".tmp") + ".png"
	p = filepath.Join(out, strings.TrimPrefix(filepath.Base(p), "."))
	s.outputMu.Lock()
	defer s.outputMu.Unlock()
	if e = os.Rename(tmp, p); e != nil {
		return nil, errors.New("无法发布绘图文件")
	}
	cleanupPNGs(out, p, time.Now())
	return fields{"imagePath": p, "mimeType": "image/png", "width": c.Bounds().Dx(), "height": c.Bounds().Dy()}, nil
}
func coverWidth(cover image.Image, n int) int {
	if cover != nil {
		return n - 92
	}
	return n
}
func (s *Service) cover(id string) image.Image {
	n, e := strconv.Atoi(id)
	if e != nil || n < 1 || n > 9999999 {
		return nil
	}
	for _, d := range []string{s.cfg.CoverDir, filepath.Join(s.cfg.StaticDir, "cover"), filepath.Join(s.cfg.StaticDir, "covers"), filepath.Join(s.cfg.StaticDir, "mai", "cover")} {
		if d == "" {
			continue
		}
		for _, v := range []int{n, n % 10000} {
			for _, base := range []string{fmt.Sprintf("%05d.png", v), fmt.Sprintf("%d.png", v), fmt.Sprintf("%05d.jpg", v)} {
				f, e := os.Open(filepath.Join(d, base))
				if e != nil {
					continue
				}
				st, e := f.Stat()
				if e != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
					_ = f.Close()
					continue
				}
				info, _, e := image.DecodeConfig(f)
				if e == nil && info.Width > 0 && info.Height > 0 && info.Width <= 4096 && info.Height <= 4096 {
					if _, e = f.Seek(0, 0); e == nil {
						if c, _, e := image.Decode(f); e == nil {
							_ = f.Close()
							return c
						}
					}
				}
				_ = f.Close()
			}
		}
	}
	return nil
}

func (s *Service) b50Grid(title, note, style string, groups [][]fields) (fields, error) {
	const width = 1260
	const tileWidth = 227
	cols := 5
	tileHeight := 106
	bg := color.RGBA{17, 28, 51, 255}
	box := color.RGBA{31, 50, 77, 255}
	accent := aqua
	switch style {
	case "maibot":
		bg = color.RGBA{43, 27, 59, 255}
		box = color.RGBA{67, 46, 84, 255}
		accent = pink
		tileHeight = 122
	case "legacy":
		bg = color.RGBA{43, 37, 30, 255}
		box = color.RGBA{71, 58, 43, 255}
		accent = color.RGBA{240, 183, 95, 255}
		tileHeight = 101
	}
	height := 136
	for _, g := range groups {
		height += 46 + max(1, (len(g)+cols-1)/cols)*tileHeight
	}
	c := image.NewRGBA(image.Rect(0, 0, width, height))
	fill(c, c.Bounds(), bg)
	fill(c, image.Rect(0, 0, width, 9), accent)
	h, body, small := s.face(36), s.face(18), s.face(15)
	for _, f := range []font.Face{h, body, small} {
		if closer, ok := f.(interface{ Close() error }); ok {
			defer closer.Close()
		}
	}
	label(c, h, ink, 32, 62, width-64, title)
	label(c, body, subdued, 34, 101, width-68, note)
	y := 123
	cached := map[string]image.Image{}
	for i, g := range groups {
		label(c, h, accent, 34, y+34, 300, []string{"B35", "B15"}[i])
		y += 45
		for j, r := range g {
			x, top := 34+(j%cols)*(tileWidth+14), y+j/cols*tileHeight
			fill(c, image.Rect(x, top, x+tileWidth, top+tileHeight-9), box)
			name := str(r, "title", "song_name", "songName")
			id := chartID(r)
			artwork, exists := cached[id]
			if !exists {
				artwork = s.cover(id)
				cached[id] = artwork
			}
			off := 10
			if artwork != nil {
				xdraw.CatmullRom.Scale(c, image.Rect(x+8, top+8, x+62, top+62), artwork, artwork.Bounds(), draw.Over, nil)
				off = 69
			}
			label(c, body, ink, x+off, top+25, tileWidth-off-6, name)
			label(c, small, subdued, x+off, top+45, tileWidth-off-6, fmt.Sprintf("#%02d  %s  %s", j+1, str(r, "type"), str(r, "level_label", "levelLabel", "level")))
			label(c, small, accent, x+off, top+64, tileWidth-off-6, fmt.Sprintf("%.4f%%  ·  RA %.0f", achievement(r), number(r, "ra", "rating")))
			label(c, small, subdued, x+10, top+tileHeight-18, tileWidth-20, fmt.Sprintf("%s  %s %s  DX %.0f", str(r, "rate", "rank"), str(r, "fc"), str(r, "fs"), number(r, "dxScore", "dx_score")))
		}
		y += max(1, (len(g)+cols-1)/cols) * tileHeight
	}
	return s.savePNG(c)
}

// cleanupPNGs only retains/removes regular files in this renderer's exact
// generated filename namespace, leaving unrelated files and symlinks alone.
func cleanupPNGs(dir, current string, now time.Time) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	type entry struct {
		name string
		time time.Time
	}
	files := []entry{}
	for _, v := range entries {
		name := v.Name()
		if !strings.HasPrefix(name, "maimai-") || !strings.HasSuffix(name, ".png") {
			continue
		}
		n := strings.TrimSuffix(strings.TrimPrefix(name, "maimai-"), ".png")
		if _, e := strconv.ParseUint(n, 10, 32); e != nil {
			continue
		}
		path := filepath.Join(dir, name)
		if path == current {
			continue
		}
		st, e := v.Info()
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		if now.Sub(st.ModTime()) >= 7*24*time.Hour {
			_ = os.Remove(path)
			continue
		}
		files = append(files, entry{name, st.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].time.After(files[j].time) })
	for _, v := range files[min(199, len(files)):] {
		_ = os.Remove(filepath.Join(dir, v.name))
	}
}
