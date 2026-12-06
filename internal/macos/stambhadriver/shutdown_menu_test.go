package stambhadriver

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func TestFindLoginPowerIcon(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.Gray{Y: 61}), image.Point{}, draw.Src)
	if _, _, ok := findLoginPowerIcon(frame); ok {
		t.Fatal("recognized a blank status bar as the power icon")
	}
	top := image.Pt(1874, 9)
	for y, row := range powerIconMask {
		for x, pixel := range row {
			tone := uint8(61)
			switch pixel {
			case '#':
				tone = 235
			case '+':
				tone = 148
			}
			frame.Set(top.X+x, top.Y+y, color.Gray{Y: tone})
		}
	}
	got, scale, ok := findLoginPowerIcon(frame)
	if got != (image.Pt(1880, 15)) || scale != 1 || !ok {
		t.Fatalf("power icon = %v at %dx, detected %v", got, scale, ok)
	}
}

func TestShutdownMenuEntryRequiresNativeMenuRows(t *testing.T) {
	lines := []shutdownMenuLine{
		{Text: "Restart", X: 95, Y: 125, Width: 140, Height: 30},
		{Text: "Shut Down", X: 95, Y: 200, Width: 210, Height: 30},
		{Text: "SIeep", X: 95, Y: 275, Width: 100, Height: 30},
	}
	p, ok := shutdownMenuEntry(lines)
	if !ok || p != (image.Pt(200, 215)) {
		t.Fatalf("entry = %v, detected %v", p, ok)
	}
	if _, ok := shutdownMenuEntry(lines[1:]); ok {
		t.Fatal("selected an unconfirmed Shut Down label")
	}
	lines[2].Y += 200
	if _, ok := shutdownMenuEntry(lines); ok {
		t.Fatal("selected a label from an unrelated layout")
	}
}
