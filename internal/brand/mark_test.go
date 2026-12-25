package brand

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"
	"testing"
)

// Keep the executable, desktop icon, title bar, tray and in-app renderings in
// sync. The publisher may also supply the exact PE to check the linked images.
func TestWindowsArtwork(t *testing.T) {
	data, err := os.ReadFile("../../winres/icon.ico")
	if err != nil {
		t.Fatal(err)
	}
	var exe []byte
	if dir := os.Getenv("HSHELL_RELEASE_DIR"); dir != "" {
		if exe, err = os.ReadFile(dir + "/HShell.exe"); err != nil {
			t.Fatal(err)
		}
	}
	if len(data) < 6 || binary.LittleEndian.Uint32(data) != 65536 {
		t.Fatal("icon header")
	}
	count := int(binary.LittleEndian.Uint16(data[4:]))
	if count < 1 || count > 30 || 6+16*count > len(data) {
		t.Fatal("image directory")
	}
	found := map[int]bool{}
	for j := range count {
		entry := data[6+16*j:]
		n := int(entry[0])
		if n == 0 {
			n = 256
		}
		size := int(binary.LittleEndian.Uint32(entry[8:]))
		offset := int(binary.LittleEndian.Uint32(entry[12:]))
		if offset+size > len(data) || size == 0 || found[n] {
			t.Fatal("invalid image", n)
		}
		found[n] = true
		raw := data[offset : offset+size]
		if len(exe) > 0 && !bytes.Contains(exe, raw) {
			t.Fatal("missing linked image", n)
		}
		img, e := png.Decode(bytes.NewReader(raw))
		if e != nil || img.Bounds().Dx() != n || img.Bounds().Dy() != n {
			t.Fatal("invalid PNG", n, e)
		}
		want := Render(n)
		for y := range n {
			for x := range n {
				if img.At(x, y) != want.At(x, y) {
					t.Fatalf("outdated %dpx icon at %d %d; regenerate with go run tools/art/appicon.go", n, x, y)
				}
			}
		}
	}
	for _, size := range []int{16, 20, 24, 28, 32, 40, 48, 56, 64, 96, 128, 256} {
		if !found[size] {
			t.Fatal("missing Windows scale", size)
		}
	}
	t.Logf("compared %d original sizes against the native renderer", count)
}
