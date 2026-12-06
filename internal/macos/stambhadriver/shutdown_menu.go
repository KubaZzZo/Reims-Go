package stambhadriver

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Nwflower/reims-go/internal/host"
	"github.com/Nwflower/reims-go/internal/qmp"
	"github.com/Nwflower/reims-go/internal/thumb"
)

//go:embed shutdown_ocr.ps1
var powerMenuOCR string

// The login window handles its power menu even when it ignores the SMC
// power-button shortcut. Read the native menu before selecting an action.
func requestLoginWindowShutdown(ctx context.Context, conn *qmp.Conn) (bool, error) {
	tmp, err := os.MkdirTemp("", "reims-arm-shutdown-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	pp, err := filepath.Abs(filepath.Join(tmp, "screen.ppm"))
	if err != nil {
		return false, err
	}
	readFrame := func() (image.Image, error) {
		format, err := qmp.ScreendumpDisplay(conn, pp, "gfx", 0)
		if err != nil {
			return nil, err
		}
		return thumb.Load(pp, format)
	}

	frame, err := readFrame()
	if err != nil {
		// Older runtimes and guests still in their boot console use the
		// existing power-button path.
		return false, nil
	}
	icon, scale, found := findLoginPowerIcon(frame)
	if !found {
		return false, nil
	}
	mice, err := qmp.QueryMice(conn)
	if err != nil {
		return true, err
	}
	if !qmp.HasCurrentAbsoluteMouse(mice) {
		return true, errors.New("the macOS login window needs an absolute pointer to use its power menu")
	}
	bounds := frame.Bounds()
	crop := image.Rect(bounds.Max.X-165*scale, 0, bounds.Max.X, 125*scale).Intersect(bounds)

	before := scalePowerMenu(frame, crop)
	if err := clickGuestPowerMenu(ctx, conn, icon, bounds); err != nil {
		return true, err
	}
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if err := waitShutdownInput(ctx, 400*time.Millisecond); err != nil {
			return true, err
		}
		frame, err = readFrame()
		if err != nil {
			return true, err
		}
		after := scalePowerMenu(frame, crop)
		if !menuAppeared(before, after) {
			continue
		}
		menuPath := filepath.Join(tmp, "menu.png")
		if err := saveShutdownMenu(menuPath, after); err != nil {
			return true, err
		}
		entry, ok := readShutdownMenu(ctx, menuPath)
		if !ok {
			continue
		}
		point := crop.Min.Add(entry.Div(3))
		// The commands live in a small popover under the detected icon.
		// Do not direct the click elsewhere even if OCR reports a match.
		if point.Y <= icon.Y+20*scale || point.Y >= icon.Y+100*scale ||
			point.X < icon.X-95*scale || point.X > icon.X+28*scale {
			break
		}
		return true, clickGuestPowerMenu(ctx, conn, point, bounds)
	}
	return true, errors.New("could not identify the macOS Shut Down option. Open the power menu in the virtual machine to shut down")
}

func clickGuestPowerMenu(ctx context.Context, conn *qmp.Conn, p image.Point, bounds image.Rectangle) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p = p.Sub(bounds.Min)
	if err := qmp.MouseButtonAt(conn, p.X, p.Y, bounds.Dx(), bounds.Dy(), "left", true); err != nil {
		_ = qmp.MouseButton(conn, "left", false)
		return err
	}
	err := waitShutdownInput(ctx, 120*time.Millisecond)
	return errors.Join(err, qmp.MouseButton(conn, "left", false))
}

func waitShutdownInput(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Intensity mask for the power symbol: a vertical stroke above a broken ring.
// Compare contrast, so the same mask works on light and dark backgrounds.
var powerIconMask = [...]string{
	"......#......",
	"......#......",
	".+#...#...#+.",
	".#....#....#.",
	"++....#....++",
	"#.....#.....#",
	"#...........#",
	"#...........#",
	"++.........++",
	".#.........#.",
	".+#.......#+.",
	"..+#+...+#+..",
	"....+###+....",
}

func findLoginPowerIcon(frame image.Image) (image.Point, int, bool) {
	b := frame.Bounds()
	best, point, scale := 0.89, image.Point{}, 0
	if b.Dx() < 640 || b.Dy() < 400 {
		return point, scale, false
	}
	for step := 1; step <= 2; step++ {
		for y := 4 * step; y <= 18*step; y++ {
			for x := b.Max.X - 96*step; x < b.Max.X-19*step; x++ {
				candidate := image.Pt(x, y)
				score := powerIconScore(frame, candidate, step)
				if score > best {
					best, point, scale = score, candidate.Add(image.Pt(6*step, 6*step)), step
				}
			}
		}
	}
	return point, scale, scale != 0
}

func powerIconScore(frame image.Image, top image.Point, step int) float64 {
	var n, sum, sum2, ink, ink2, dot float64
	for y, row := range powerIconMask {
		for x, token := range row {
			var weight float64
			if token == '#' {
				weight = 1
			} else if token == '+' {
				weight = .5
			}
			c := color.GrayModel.Convert(frame.At(top.X+x*step, top.Y+y*step)).(color.Gray)
			val := float64(c.Y)
			n++
			sum, sum2 = sum+val, sum2+val*val
			ink, ink2 = ink+weight, ink2+weight*weight
			dot += weight * val
		}
	}
	variance := sum2 - sum*sum/n
	if variance < 10000 {
		return 0
	}
	return math.Abs(dot-sum*ink/n) / math.Sqrt(variance*(ink2-ink*ink/n))
}

func scalePowerMenu(frame image.Image, crop image.Rectangle) *image.RGBA {
	result := image.NewRGBA(image.Rect(0, 0, crop.Dx()*3, crop.Dy()*3))
	for y := range result.Bounds().Dy() {
		for x := range result.Bounds().Dx() {
			result.Set(x, y, frame.At(crop.Min.X+x/3, crop.Min.Y+y/3))
		}
	}
	return result
}

func menuAppeared(before, after *image.RGBA) bool {
	// Ignore the status bar highlight around the power button. An open menu
	// changes a substantial region below it, including its background.
	changed := 0
	for y := 90; y < after.Bounds().Dy(); y += 6 {
		for x := 0; x < after.Bounds().Dx(); x += 6 {
			a, b := before.RGBAAt(x, y), after.RGBAAt(x, y)
			if absColorDelta(a.R, b.R)+absColorDelta(a.G, b.G)+absColorDelta(a.B, b.B) > 65 {
				changed++
			}
		}
	}
	return changed > 250
}

func absColorDelta(a, b uint8) int {
	return max(int(a), int(b)) - min(int(a), int(b))
}

func saveShutdownMenu(path string, img image.Image) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(file, img), file.Close())
}

type shutdownMenuLine struct {
	Text          string
	X, Y          float64
	Width, Height float64
}

func readShutdownMenu(ctx context.Context, path string) (image.Point, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	units := utf16.Encode([]rune(powerMenuOCR))
	script := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(script[i*2:], unit)
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(script))
	cmd.Env = append(os.Environ(), "REIMS_ARM_POWER_MENU_CAPTURE="+path)
	host.HideConsole(cmd)
	data, err := cmd.Output()
	if err != nil {
		return image.Point{}, false
	}
	var lines []shutdownMenuLine
	if json.Unmarshal(data, &lines) != nil {
		return image.Point{}, false
	}
	return shutdownMenuEntry(lines)
}

func shutdownMenuEntry(lines []shutdownMenuLine) (image.Point, bool) {
	normal := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	for i := 1; i+1 < len(lines); i++ {
		a, b, c := lines[i-1], lines[i], lines[i+1]
		switch [3]string{normal(a.Text), normal(b.Text), normal(c.Text)} {
		case [3]string{"restart", "shutdown", "sleep"}, [3]string{"restart", "shutdown", "sieep"},
			[3]string{"重新启动", "关机", "睡眠"}, [3]string{"重新啟動", "關機", "睡眠"}:
			if math.Abs(a.X-b.X) <= 30 && math.Abs(c.X-b.X) <= 30 &&
				b.Y-a.Y >= 35 && b.Y-a.Y <= 160 && c.Y-b.Y >= 35 && c.Y-b.Y <= 160 {
				return image.Pt(int(b.X+b.Width/2), int(b.Y+b.Height/2)), true
			}
		}
	}
	return image.Point{}, false
}
