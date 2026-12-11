package media

import (
	_ "embed"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/NotoSansSC-Regular.ttf
var watermarkFontData []byte

var watermarkFont = sync.OnceValues(func() (*opentype.Font, error) {
	return opentype.Parse(watermarkFontData)
})

type Watermark struct {
	Image    image.Image
	opacity  uint8
	position int
}

func (s WatermarkSettings) Overlay() (*Watermark, error) {
	var mark image.Image
	var err error
	if s.Type == "image" {
		mark, err = loadWatermarkPNG(s.ImagePath)
	} else {
		mark, err = s.renderText()
	}
	if err != nil {
		return nil, err
	}
	return s.OverlayForImage(mark), nil
}

func (s WatermarkSettings) OverlayForImage(mark image.Image) *Watermark {
	return &Watermark{Image: mark, opacity: uint8((s.Opacity*255 + 50) / 100), position: s.Position}
}

func ParseWatermarkColor(value string) (color.RGBA, error) {
	if len(value) != 7 || value[0] != '#' {
		return color.RGBA{}, errors.New("无效的水印颜色。")
	}
	n, err := strconv.ParseUint(value[1:], 16, 24)
	return color.RGBA{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n), A: 255}, err
}

func (s WatermarkSettings) renderText() (image.Image, error) {
	fill, err := ParseWatermarkColor(s.Color)
	if err != nil {
		return nil, err
	}
	parsed, err := watermarkFont()
	if err != nil {
		return nil, errors.New("无法加载文字水印字体。")
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: float64(s.FontSize), DPI: 72})
	if err != nil {
		return nil, errors.New("无法加载文字水印字体。")
	}
	defer face.Close()
	for _, char := range s.Text {
		if _, ok := face.GlyphAdvance(char); !ok {
			return nil, errors.New("水印文字含有当前字体不支持的字符。")
		}
	}
	bounds, _ := font.BoundString(face, s.Text)
	left, top := bounds.Min.X.Floor(), bounds.Min.Y.Floor()
	width, height := bounds.Max.X.Ceil()-left, bounds.Max.Y.Ceil()-top
	if width <= 0 || height <= 0 {
		return nil, errors.New("请输入可以显示的水印文字。")
	}
	mark := image.NewRGBA(image.Rect(0, 0, width, height))
	drawer := font.Drawer{Dst: mark, Src: image.NewUniform(fill), Face: face, Dot: fixed.P(-left, -top)}
	drawer.DrawString(s.Text)
	return mark, nil
}

func loadWatermarkPNG(path string) (image.Image, error) {
	invalid := errors.New("无法读取静态 PNG 水印，请检查文件路径、格式与读取权限。")
	if !ValidWatermarkPath(path) {
		return nil, invalid
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, invalid
	}
	defer root.Close()
	path = filepath.FromSlash(path)
	stat, err := root.Stat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return nil, invalid
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer file.Close()
	const maxWatermarkBytes = 50 << 20
	if stat.Size() > maxWatermarkBytes {
		return nil, errors.New("水印素材文件不能超过 50 MB。")
	}
	config, err := png.DecodeConfig(io.LimitReader(file, maxWatermarkBytes))
	if err != nil || config.Width <= 0 || config.Height <= 0 || AnimatedPNG(file) {
		return nil, invalid
	}
	if config.Height > MaxImagePixels || config.Width > MaxImagePixels/config.Height {
		return nil, errors.New("水印素材的像素总数不能超过 800 万。")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, invalid
	}
	mark, err := png.Decode(io.LimitReader(file, maxWatermarkBytes))
	if err != nil {
		return nil, invalid
	}
	return mark, nil
}

func (mark *Watermark) Apply(src image.Image) image.Image {
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	margin := min(12, width/8, height/8)
	stamp := mark.Image
	stampWidth, stampHeight := stamp.Bounds().Dx(), stamp.Bounds().Dy()
	maxWidth, maxHeight := width-2*margin, height-2*margin
	if stampWidth > maxWidth || stampHeight > maxHeight {
		scale := min(float64(maxWidth)/float64(stampWidth), float64(maxHeight)/float64(stampHeight))
		stampWidth, stampHeight = max(1, int(float64(stampWidth)*scale)), max(1, int(float64(stampHeight)*scale))
		scaled := image.NewRGBA(image.Rect(0, 0, stampWidth, stampHeight))
		xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), stamp, stamp.Bounds(), draw.Src, nil)
		stamp = scaled
	}
	x := [...]int{margin, (width - stampWidth) / 2, width - stampWidth - margin}
	y := [...]int{margin, (height - stampHeight) / 2, height - stampHeight - margin}
	position := mark.position - 1
	area := image.Rect(0, 0, stampWidth, stampHeight).Add(image.Pt(x[position%3], y[position/3]))
	result := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(result, result.Bounds(), src, bounds.Min, draw.Src)
	draw.DrawMask(result, area, stamp, stamp.Bounds().Min, image.NewUniform(color.Alpha{A: mark.opacity}), image.Point{}, draw.Over)
	return result
}

type WatermarkSettings struct {
	Enabled   bool   `json:"enabled"`
	Type      string `json:"type"`
	Text      string `json:"text"`
	FontSize  int    `json:"font_size"`
	Color     string `json:"color"`
	ImagePath string `json:"image_path"`
	Opacity   int    `json:"opacity"`
	Position  int    `json:"position"`
	MinWidth  int    `json:"min_width"`
	MinHeight int    `json:"min_height"`
}

func DefaultWatermarkSettings() WatermarkSettings {
	return WatermarkSettings{
		Type: "text", Text: "NextBuf Community", FontSize: 14, Color: "#ffffff",
		ImagePath: "static/images/watermark.png", Opacity: 80, Position: 9, MinWidth: 300, MinHeight: 300,
	}
}

func ValidWatermarkPath(path string) bool {
	return utf8.ValidString(path) && utf8.RuneCountInString(path) <= 240 && !strings.ContainsFunc(path, unicode.IsControl) && fs.ValidPath(path) && !strings.ContainsAny(path, "\\:") &&
		filepath.IsLocal(filepath.FromSlash(path)) && strings.EqualFold(filepath.Ext(path), ".png")
}
