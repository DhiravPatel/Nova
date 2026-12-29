package qr

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func texts() (out []string) {
	for _, n := range []int{1, 14, 20, 40, 60, 80, 105, 120, 150, 180, 210, 250, 285, 330, 360, 410} {
		out = append(out, ("otpauth://totp/NOVA:dana@web-1?secret=" + strings.Repeat("ABCDEFGHJKLMNPQRSTUVWXYZ234567", 14))[:n])
	}
	return out
}

func TestShape(t *testing.T) {
	for _, s := range texts() {
		m, err := Rows(s)
		if err != nil {
			t.Fatal(len(s), err)
		}
		if n := len(m); (n-17)%4 != 0 || len(m[0]) != n || !strings.HasPrefix(m[0], "11111110") || !strings.HasPrefix(m[n-1], "11111110") {
			t.Fatal(len(s), n)
		}
	}
	if _, err := Rows(strings.Repeat("x", 500)); err == nil {
		t.Fatal("too long")
	}
}

// A reader that somebody else wrote has to understand every size.
func TestARealReader(t *testing.T) {
	zbar, err := exec.LookPath("zbarimg")
	if err != nil {
		t.Skip("needs zbarimg from the package zbar-tools")
	}
	dir := t.TempDir()
	for i, s := range texts() {
		m, err := Rows(s)
		if err != nil {
			t.Fatal(err)
		}
		const z = 8
		img := image.NewGray(image.Rect(0, 0, (len(m)+8)*z, (len(m)+8)*z))
		for y := range img.Rect.Dy() {
			for x := range img.Rect.Dx() {
				r, c := y/z-4, x/z-4
				if r < 0 || c < 0 || r >= len(m) || c >= len(m) || m[r][c] == '0' {
					img.SetGray(x, y, color.Gray{Y: 255})
				}
			}
		}
		p := filepath.Join(dir, fmt.Sprintf("%02d.png", i))
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
		out, err := exec.Command(zbar, "-q", "--raw", p).Output()
		if err != nil || strings.TrimSuffix(string(out), "\n") != s {
			t.Errorf("%d letters were not read: %v", len(s), err)
		}
	}
}
