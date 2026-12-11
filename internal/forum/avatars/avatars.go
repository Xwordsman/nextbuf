// Package avatars generates the forum's built-in member avatars.
package avatars

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

const defaultPrefix = "/assets/member-avatars/v1/"

//go:embed layers
var artwork embed.FS

var (
	backgrounds = loadLayer("Background", "clean", "clean", "pattern1", "pattern2", "pattern3", "pattern4", "pattern5", "pattern6", "pattern7", "pattern8", "pattern9")
	faces       = loadLayer("Base", "1", "QY-02")
	shirts      = loadLayer("Shirt", "chocker", "Collared", "Crew", "Leisure", "Open")
	eyebrows    = loadLayer("Eyebrows", "dot", "Doubt", "Eyelashes Down-1", "Eyelashes Down", "Eyelashes Up", "Up")
	eyes        = loadLayer("Eyes", "Disdain", "Eyes", "Eyeshadow", "Large and small eyes", "Round", "Smiling", "stare")
	facialHair  = loadLayer("Facial Hair", "Scruff")[0]
	mouths      = loadLayer("Mouth", "Frown", "indifferent", "Laughing", "Nervous", "open", "Pucker", "QY-01", "Sad", "Smile-1", "Smile-2", "Smile")
	noses       = loadLayer("Nose", "Curve", "Flat", "Pointed", "Round", "tilt")
	hairStyles  = loadLayer("Hair", "Danny Phantom", "Double Ponytail", "Doug Funny", "Fonze", "Full", "handsome", "Mr Clean", "Mr T", "Pixie", "QY-03", "QY-04", "QY-05", "Short", "Turban", "爆炸头", "大波浪", "齐刘海", "秃头")
	ears        = loadLayer("Ear", "Attached", "Detached")
	earrings    = loadLayer("Ear Ring", "Hoop", "Stud")
	glasses     = loadLayer("Glasses", "egg", "Round-1", "Round", "star")

	backgroundColors = []string{"#E0DDFF", "#D2EFF3", "#FFEDEF", "#FFEBA4", "#F4D150", "#FC909F", "#6BD9E9", "#9287FF"}
	skinColors       = []string{"#F9C9B6", "#F9C9B6", "#F9C9B6", "#F9C9B6", "#AC6651", "#77311D", "#FFDACB"}
	hairColors       = []string{"#000000", "#FFFFFF", "#F4D150", "#FC909F", "#6BD9E9", "#9287FF", "#362100", "#562400", "#5B3800", "#FF4D6B", "#000056", "#CB7F50", "#F6CF45", "#876565"}
	facialHairColors = []string{"#222F37", "#612507", "#F3D010"}
	shirtColors      = [][2]string{
		{"#000000", "#AFAFAF"}, {"#FFFFFF", "#A1A1A1"}, {"#F4D150", "#FFEBA4"},
		{"#FC909F", "#FFEDEF"}, {"#6BD9E9", "#D2EFF3"}, {"#9287FF", "#E0DDFF"},
		{"#E97C17", "#D4975E"}, {"#B4B0CD", "#E4E2F1"}, {"#878787", "#B6B6B6"},
		{"#CA475A", "#D86072"}, {"#0C4F2F", "#3D8160"}, {"#354161", "#579B7A"},
	}
)

type part struct {
	name string
	svg  string
}

func loadLayer(directory string, names ...string) []part {
	// Each source SVG can reuse IDs like clip0. Namespace them by layer before composing.
	prefix := strings.ToLower(strings.ReplaceAll(directory, " ", "-")) + "-"
	refs := strings.NewReplacer(`id="`, `id="`+prefix, `url(#`, `url(#`+prefix, `href="#`, `href="#`+prefix)
	parts := make([]part, 0, len(names))
	for _, name := range names {
		path := "layers/" + directory + "/" + name + ".svg"
		data, err := artwork.ReadFile(path)
		if err != nil {
			panic(err)
		}
		svg := strings.TrimSpace(string(data))
		start := strings.IndexByte(svg, '>')
		if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") || start < 0 {
			panic("invalid avatar layer: " + path)
		}
		inner := strings.TrimSpace(svg[start+1 : len(svg)-len("</svg>")])
		parts = append(parts, part{name: name, svg: refs.Replace(inner)})
	}
	return parts
}

// DefaultURL derives a cacheable address from a member's stable username.
func DefaultURL(username string) string {
	if username == "" {
		return ""
	}
	seed := sha256.Sum256([]byte(username))
	return defaultPrefix + hex.EncodeToString(seed[:]) + ".svg"
}

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+defaultPrefix+"{filename}", serveDefault)
}

func serveDefault(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	digest, ok := strings.CutSuffix(filename, ".svg")
	if !ok || len(digest) != sha256.Size*2 {
		http.NotFound(w, r)
		return
	}
	var seed [sha256.Size]byte
	if _, err := hex.Decode(seed[:], []byte(digest)); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filename, time.Time{}, strings.NewReader(draw(seed)))
}

func draw(seed [sha256.Size]byte) string {
	random := rand.New(rand.NewChaCha8(seed))
	pick := func(parts []part) part { return parts[random.IntN(len(parts))] }
	color := func(palette []string) string { return palette[random.IntN(len(palette))] }

	skin := color(skinColors)
	shirt := shirtColors[random.IntN(len(shirtColors))]
	hair := pick(hairStyles)
	var svg strings.Builder
	svg.WriteString(`<svg width="380" height="380" viewBox="0 0 380 380" fill="none" xmlns="http://www.w3.org/2000/svg">`)
	write := func(layer part, colors ...string) {
		content := layer.svg
		if len(colors) > 0 {
			content = strings.ReplaceAll(content, "{{color[0]}}", colors[0])
		}
		if len(colors) > 1 {
			content = strings.ReplaceAll(content, "{{color[1]}}", colors[1])
		}
		svg.WriteString(content)
	}
	write(pick(backgrounds), color(backgroundColors))
	write(pick(faces), skin)
	write(pick(shirts), shirt[:]...)
	write(pick(eyebrows))
	write(pick(eyes))
	if hair.name != "Double Ponytail" && hair.name != "Full" && random.IntN(100) < 12 {
		write(facialHair, color(facialHairColors))
	}
	write(pick(mouths))
	write(pick(noses))
	write(hair, color(hairColors))
	write(pick(ears), skin)
	if random.IntN(100) < 20 {
		write(pick(earrings))
	}
	if random.IntN(100) < 35 {
		write(pick(glasses))
	}
	svg.WriteString("</svg>")
	return svg.String()
}
