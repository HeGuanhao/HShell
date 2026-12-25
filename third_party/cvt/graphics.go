package cvt

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"slices"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

// maxImageDimension is the largest width and height of an image, like in
// kitty.
const maxImageDimension = 10000

// Limits of cvt, not of kitty, that keep every command from scanning more than
// this many images or placements of a screen. A placement is also at most this
// many cells wide and high, which keeps the arithmetic from overflowing on
// 32-bit systems.
const (
	maxImages     = 4096
	maxPlacements = 4096
	maxCells      = maxImageDimension
)

// The limits of the images a program can send, which are those of kitty. They
// are variables for the tests.
var (
	// maxImageStorage is the most memory the images of a screen can use.
	maxImageStorage = 320 << 20
	// maxTransfer is the most data a chunked transfer can buffer.
	maxTransfer = maxImageStorage
)

// ImagePlacement is an image a program put on the screen, with the kitty
// graphics protocol or as a sixel.
//
// A host draws the part of Image given by Source scaled to fill Bounds, minus
// Offset: the image starts Offset pixels to the right and below the top-left
// corner of Bounds, and ends at the bottom-right corner of Bounds. Bounds can
// extend past the screen, for example when the image is taller than it, so the
// host must clip it. Images do not go to the scrollback: a placement is
// dropped once it is scrolled off the screen.
type ImagePlacement struct {
	Image  image.Image     // the whole image
	Source image.Rectangle // the part of Image to show
	Bounds uv.Rectangle    // the cells it covers, in screen coordinates
	Offset image.Point     // where it starts within the top-left cell, in pixels
	Z      int             // its z-index, as in kitty: negative is drawn below the text
}

// Images returns the images on the active screen, lowest Z first. Images with
// the same Z are in the order they were transmitted in. The main and the
// alternate screen have their own images.
func (e *Emulator) Images() []ImagePlacement {
	ps := slices.Clone(e.view().gfx.placements)
	slices.SortStableFunc(ps, func(a, b *placement) int {
		return cmp.Or(cmp.Compare(a.z, b.z), cmp.Compare(a.img.seq, b.img.seq))
	})
	images := make([]ImagePlacement, len(ps))
	for i, p := range ps {
		images[i] = ImagePlacement{p.img.img, p.src, p.bounds(), p.offset, p.z}
	}
	return images
}

// kimage is an image sent by a program.
type kimage struct {
	img image.Image
	// id and number are those the program gave it, or zero.
	id, number int
	// seq is the order the image was stored in.
	seq int
	// size is the memory it uses.
	size int
	// refs is the number of placements of the image.
	refs int
}

// key returns the key of the image in [graphics.images]. Images without an id
// can't be referred to, and are keyed by a negative number.
func (im *kimage) key() int {
	if im.id != 0 {
		return im.id
	}
	return -im.seq
}

// placement is an image shown on a screen.
type placement struct {
	img *kimage
	id  int // the placement id, or zero
	src image.Rectangle
	// pos is the top-left cell, which is above the screen when the image was
	// scrolled up. cols and rows are the number of cells.
	pos        image.Point
	cols, rows int
	offset     image.Point
	// cell is the size of a cell in pixels when it was placed.
	cell image.Point
	z    int
	// sixel is set for the placements of sixel images, which unlike those of
	// kitty are cut where text is written over them.
	sixel bool
}

func (p *placement) bounds() uv.Rectangle {
	return image.Rect(p.pos.X, p.pos.Y, p.pos.X+p.cols, p.pos.Y+p.rows)
}

// clip removes the rows of p above top and below bottom, cutting the source to
// match. It returns true if nothing is left.
func (p *placement) clip(top, bottom int) bool {
	if p.pos.Y+p.rows <= top || p.pos.Y > bottom {
		return true
	}
	// The pixels of the source per pixel of the screen.
	scale := float64(p.src.Dy()) / float64(p.rows*p.cell.Y-p.offset.Y)
	if k := top - p.pos.Y; k > 0 {
		cut := int(math.Round(scale * float64(k*p.cell.Y-p.offset.Y)))
		if cut >= p.src.Dy() {
			return true
		}
		p.src.Min.Y += cut
		p.pos.Y += k
		p.rows -= k
		p.offset.Y = 0
	}
	if k := p.pos.Y + p.rows - 1 - bottom; k > 0 {
		h := int(math.Round(scale * float64((p.rows-k)*p.cell.Y-p.offset.Y)))
		if h <= 0 {
			return true
		}
		p.src.Max.Y = min(p.src.Max.Y, p.src.Min.Y+h)
		p.rows -= k
	}
	return false
}

// graphics holds the images of a screen.
type graphics struct {
	images     map[int]*kimage
	placements []*placement
	// used is the memory the images use, and seq and nextID are used to number
	// the images and to give them ids.
	used   int
	seq    int
	nextID int
	// last is the newest image.
	last *kimage
	// sixels is the number of placements of sixel images.
	sixels int
}

// byNumber returns the newest image with the number, or nil.
func (g *graphics) byNumber(number int) (newest *kimage) {
	for _, im := range g.images {
		if im.number == number && (newest == nil || im.seq > newest.seq) {
			newest = im
		}
	}
	return newest
}

// freeID returns an id no image has.
func (g *graphics) freeID() int {
	for {
		g.nextID++
		if g.images[g.nextID] == nil {
			return g.nextID
		}
	}
}

// store adds an image, replacing the one with the same id, and frees the
// oldest images if there are too many or they use too much memory.
func (g *graphics) store(im *kimage) {
	// Like kitty, forget the last image if it has no id and no placement, as
	// the program can't refer to it. No other image can be in that state.
	if last := g.last; last != nil && last.id == 0 && last.refs == 0 {
		g.free(last)
	}
	if old := g.images[im.id]; old != nil && im.id != 0 {
		g.removeImage(old)
	}
	if g.images == nil {
		g.images = make(map[int]*kimage)
	}
	g.seq++
	im.seq = g.seq
	g.last = im
	g.images[im.key()] = im
	g.used += im.size
	for g.used > maxImageStorage || len(g.images) > maxImages {
		if !g.removeOldest(im) {
			break
		}
	}
}

// removeOldest removes an image other than im and its placements, which is the
// oldest one without placements if there is one. It returns false if there is
// no such image.
func (g *graphics) removeOldest(im *kimage) bool {
	var oldest *kimage
	for _, other := range g.images {
		if other == im {
			continue
		}
		if oldest == nil || cmp.Or(cmp.Compare(min(other.refs, 1), min(oldest.refs, 1)), cmp.Compare(other.seq, oldest.seq)) < 0 {
			oldest = other
		}
	}
	if oldest == nil {
		return false
	}
	g.removeImage(oldest)
	return true
}

// free forgets an image.
func (g *graphics) free(im *kimage) {
	if g.images[im.key()] == im {
		delete(g.images, im.key())
		g.used -= im.size
	}
}

// removeImage removes an image and its placements.
func (g *graphics) removeImage(im *kimage) {
	g.removePlacements(func(p *placement) bool { return p.img == im }, true)
	g.free(im)
}

// removePlacements removes the placements drop returns true for, which may
// change the ones it keeps. It frees their images that are left without
// placements if free is set, and those that have no id in any case, as the
// program can't refer to them anymore.
func (g *graphics) removePlacements(drop func(*placement) bool, free bool) {
	var unused []*kimage
	g.placements = slices.DeleteFunc(g.placements, func(p *placement) bool {
		if !drop(p) {
			return false
		}
		if p.sixel {
			g.sixels--
		}
		if p.img.refs--; p.img.refs == 0 && (free || p.img.id == 0) {
			unused = append(unused, p.img)
		}
		return true
	})
	for _, im := range unused {
		g.free(im)
	}
}

// addPlacement adds a placement, removing the oldest one if there are too many.
func (g *graphics) addPlacement(p *placement) {
	p.img.refs++
	g.placements = append(g.placements, p)
	if p.sixel {
		g.sixels++
	}
	g.trimPlacements()
}

// trimPlacements removes the oldest placements while there are too many.
func (g *graphics) trimPlacements() {
	n := len(g.placements) - maxPlacements
	if n <= 0 {
		return
	}
	// The placements are gone over in order, from the oldest.
	g.removePlacements(func(*placement) bool { n--; return n >= 0 }, false)
}

// scrollPlacements moves the placements the way the lines from line y to the
// bottom of the scroll region are scrolled down by n lines, or up if n is
// negative, following kitty: when the whole screen scrolls, all the placements
// move, and are dropped once they are off the screen. When only a part does,
// the placements inside it move, and are cut where they leave it, while the
// others stay.
func (s *Screen) scrollPlacements(y, n int) {
	top, bottom := y, s.scroll.Max.Y-1
	screen := s.Bounds()
	if top == 0 && bottom == screen.Max.Y-1 && s.fullWidth() {
		s.gfx.removePlacements(func(p *placement) bool {
			p.pos.Y += n
			return !p.bounds().Overlaps(screen)
		}, false)
		return
	}
	s.gfx.removePlacements(func(p *placement) bool {
		if p.pos.Y < top || p.pos.Y+p.rows-1 > bottom || p.pos.X < s.scroll.Min.X || p.pos.X+p.cols > s.scroll.Max.X {
			return false
		}
		p.pos.Y += n
		return p.clip(top, bottom)
	}, false)
}

// dropOffscreenPlacements removes the placements that are not on the screen.
func (s *Screen) dropOffscreenPlacements() {
	screen := s.Bounds()
	s.gfx.removePlacements(func(p *placement) bool { return !p.bounds().Overlaps(screen) }, false)
}

// upload is a chunked transfer in progress.
type upload struct {
	// opts are those of the first chunk, but for the quiet mode.
	opts kitty.Options
	data []byte
}

// handleGraphics handles a kitty graphics protocol command.
func (e *Emulator) handleGraphics(data []byte) bool {
	if len(data) == 0 || data[0] != 'G' {
		return false
	}
	ctrl, payload, _ := strings.Cut(string(data[1:]), ";")
	var o kitty.Options
	_ = o.UnmarshalText([]byte(ctrl)) // never fails
	// UnmarshalText takes m=0 as a chunk too, and does not parse C.
	keys := strings.Split(ctrl, ",")
	o.Chunk = slices.Contains(keys, "m=1")
	o.DoNotMoveCursor = slices.Contains(keys, "C=1")
	// Like kitty, ignore commands with numbers that are out of range.
	if slices.ContainsFunc([]int{
		o.ID, o.PlacementID, o.Number, o.ImageWidth, o.ImageHeight, o.X, o.Y, o.Width, o.Height,
		o.OffsetX, o.OffsetY, o.Columns, o.Rows, o.ParentID,
	}, func(v int) bool { return v < 0 || int64(v) > math.MaxUint32 }) {
		return true
	}
	if o.ID != 0 && o.Number != 0 {
		e.graphicsReply(&o, o.ID, errors.New("EINVAL:Must not specify both image id and image number"))
		return true
	}

	switch o.Action {
	case 0, kitty.Transmit, kitty.TransmitAndPut, kitty.Query:
		e.transmit(o, []byte(payload))
	case kitty.Put:
		e.putStored(&o)
	case kitty.Delete:
		e.deleteImages(&o)
	case kitty.Frame, kitty.Animate, kitty.Compose:
		e.graphicsReply(&o, o.ID, errors.New("EINVAL:Animation is not supported"))
	}
	return true
}

// graphicsReply sends the reply to a command, as kitty does: only if it has an
// image id or number, and unless the quiet mode silences it.
func (e *Emulator) graphicsReply(o *kitty.Options, id int, err error) {
	if o.Quiet != 0 && (err == nil || o.Quiet > 1) || id == 0 && o.Number == 0 {
		return
	}
	var opts []string
	if id != 0 {
		opts = append(opts, fmt.Sprintf("i=%d", id))
	}
	if o.Number != 0 {
		opts = append(opts, fmt.Sprintf("I=%d", o.Number))
	}
	if o.PlacementID != 0 {
		opts = append(opts, fmt.Sprintf("p=%d", o.PlacementID))
	}
	msg := "OK"
	if err != nil {
		msg = err.Error()
	}
	e.sendInput(ansi.KittyGraphics([]byte(msg), opts...))
}

// transmit handles a command that sends image data, which is a chunk of it
// if a chunked transfer is in progress.
func (e *Emulator) transmit(o kitty.Options, payload []byte) {
	query := o.Action == kitty.Query
	u := e.upload
	switch {
	case query || u == nil:
		if query && o.ID == 0 {
			return
		}
		if err := checkTransmission(&o); err != nil {
			e.graphicsReply(&o, o.ID, err)
			return
		}
		if o.Number != 0 && o.ID == 0 && !query {
			o.ID = e.scr.gfx.freeID()
		}
		u = &upload{opts: o}
		if !query {
			e.upload = u
		}
	case o.Quiet != 0:
		u.opts.Quiet = o.Quiet
	}

	more := o.Chunk && !query
	var err error
	// Like kitty, accept data without the padding.
	payload = bytes.TrimRight(payload, "=")
	if len(u.data)+base64.RawStdEncoding.DecodedLen(len(payload)) > maxTransfer {
		err = errors.New("EFBIG:Too much data")
	} else if u.data, err = base64.RawStdEncoding.AppendDecode(u.data, payload); err != nil {
		err = errors.New("EINVAL:Failed to decode base64 data")
	}
	if err == nil && more {
		return
	}
	if !query {
		e.upload = nil
	}
	o = u.opts
	var im *kimage
	if err == nil {
		im, err = decodeImage(&o, u.data)
	}
	if err == nil && !query {
		e.scr.gfx.store(im)
		if o.Action == kitty.TransmitAndPut {
			err = e.put(&o, im)
		}
	}
	e.graphicsReply(&o, o.ID, err)
}

// checkTransmission checks the options of the first chunk of image data.
func checkTransmission(o *kitty.Options) error {
	if o.ImageWidth > maxImageDimension || o.ImageHeight > maxImageDimension {
		return fmt.Errorf("EINVAL:Image too large, width or height greater than %d", maxImageDimension)
	}
	switch o.Transmission {
	case 0, kitty.Direct:
	case kitty.File, kitty.TempFile, kitty.SharedMemory:
		// The error is the one kitty gives for any file it can't read.
		return errors.New("EBADF:Failed to read image file")
	default:
		return fmt.Errorf("EINVAL:Unknown transmission type: %c", o.Transmission)
	}
	switch o.Format {
	case 0, kitty.RGBA, kitty.RGB:
		if o.ImageWidth == 0 || o.ImageHeight == 0 {
			return errors.New("EINVAL:Zero width/height not allowed")
		}
		if o.ImageWidth*o.ImageHeight*4 > maxImageStorage {
			return errors.New("ENOSPC:Failed to store image data in cache")
		}
	case kitty.PNG:
	default:
		return fmt.Errorf("EINVAL:Unknown image format: %d", o.Format)
	}
	if o.Compression != 0 && o.Compression != kitty.Zlib {
		return fmt.Errorf("EINVAL:Unknown image compression: %c", o.Compression)
	}
	return nil
}

// decodeImage decodes the data of an image into a non-premultiplied image.
func decodeImage(o *kitty.Options, data []byte) (*kimage, error) {
	w, h, bpp := o.ImageWidth, o.ImageHeight, 4
	if o.Format == kitty.RGB {
		bpp = 3
	}
	isPNG := o.Format == kitty.PNG
	want := w * h * bpp
	if o.Compression == kitty.Zlib {
		limit := want
		if isPNG {
			limit = maxImageStorage
		}
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("EINVAL:Failed to inflate image data with error: %w", err)
		}
		if data, err = io.ReadAll(io.LimitReader(zr, int64(limit)+1)); err != nil {
			return nil, fmt.Errorf("EINVAL:Failed to inflate image data with error: %w", err)
		}
		if !isPNG && len(data) != want {
			return nil, errors.New("EINVAL:Image data size post inflation does not match expected size")
		}
	}

	var m *image.NRGBA
	switch {
	case isPNG:
		var err error
		if m, err = decodePNG(data); err != nil {
			return nil, err
		}
	case len(data) < want:
		return nil, fmt.Errorf("ENODATA:Insufficient image data: %d < %d", len(data), want)
	case len(data) > want:
		return nil, fmt.Errorf("EINVAL:Image dimensions: %dx%d do not match data size: %d, expected size: %d", w, h, len(data), want)
	case bpp == 4:
		m = &image.NRGBA{Pix: data, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	default:
		m = image.NewNRGBA(image.Rect(0, 0, w, h))
		for i, j := 0, 0; i < len(m.Pix); i, j = i+4, j+3 {
			m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = data[j], data[j+1], data[j+2], 0xff
		}
	}
	return &kimage{img: m, id: o.ID, number: o.Number, size: cap(m.Pix)}, nil
}

// decodePNG decodes a PNG image, checking its size before it allocates it.
func decodePNG(data []byte) (*image.NRGBA, error) {
	c, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("EBADPNG:%w", err)
	}
	if c.Width > maxImageDimension || c.Height > maxImageDimension {
		return nil, fmt.Errorf("EINVAL:Image too large, width or height greater than %d", maxImageDimension)
	}
	// The decoder uses 8 bytes per pixel for the 16-bit models.
	bpp := 4
	if c.ColorModel == color.RGBA64Model || c.ColorModel == color.NRGBA64Model || c.ColorModel == color.Gray16Model {
		bpp = 8
	}
	if c.Width*c.Height*bpp > maxImageStorage {
		return nil, errors.New("ENOSPC:Failed to store image data in cache")
	}
	m, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("EBADPNG:%w", err)
	}
	if n, ok := m.(*image.NRGBA); ok {
		return n, nil
	}
	n := image.NewNRGBA(m.Bounds())
	draw.Draw(n, n.Rect, m, m.Bounds().Min, draw.Src)
	return n, nil
}

// putStored handles a command that shows an image that was sent before.
func (e *Emulator) putStored(o *kitty.Options) {
	if o.ID == 0 && o.Number == 0 {
		return
	}
	g := &e.scr.gfx
	im := g.images[o.ID]
	if o.ID == 0 {
		im = g.byNumber(o.Number)
	}
	if im == nil {
		e.graphicsReply(o, o.ID, fmt.Errorf("ENOENT:Put command refers to non-existent image with id: %d and number: %d", o.ID, o.Number))
		return
	}
	err := e.put(o, im)
	if err != nil {
		e.graphicsReply(o, o.ID, err)
		return
	}
	e.graphicsReply(o, im.id, nil)
}

// put shows an image at the cursor, and moves the cursor past it, as kitty
// does.
func (e *Emulator) put(o *kitty.Options, im *kimage) error {
	if o.VirtualPlacement || o.ParentID != 0 {
		return errors.New("EINVAL:Unicode placeholders and relative placements are not supported")
	}
	bounds := im.img.Bounds()
	w, h := cmp.Or(o.Width, bounds.Dx()), cmp.Or(o.Height, bounds.Dy())
	// Clamp the position and size first so that adding them can't overflow.
	x, y := min(o.X, bounds.Max.X), min(o.Y, bounds.Max.Y)
	src := image.Rect(x, y, x+min(w, bounds.Dx()), y+min(h, bounds.Dy())).Intersect(bounds)
	if src.Empty() {
		return errors.New("EINVAL:The source rectangle is outside of the image")
	}

	cw, ch := max(e.cellWidth, 1), max(e.cellHeight, 1)
	p := &placement{
		img:    im,
		src:    src,
		pos:    e.scr.cur.Position,
		cols:   min(o.Columns, maxCells),
		rows:   min(o.Rows, maxCells),
		offset: image.Pt(min(o.OffsetX, cw-1), min(o.OffsetY, ch-1)),
		cell:   image.Pt(cw, ch),
		z:      o.Z,
	}
	if im.id != 0 {
		p.id = o.PlacementID
	}
	// Kitty rounds up the size in cells.
	sw, sh := int64(src.Dx()), int64(src.Dy())
	switch {
	case p.cols == 0 && p.rows == 0:
		p.cols = cells(sw+int64(p.offset.X), int64(cw))
		p.rows = cells(sh+int64(p.offset.Y), int64(ch))
	case p.cols == 0:
		p.cols = cells((int64(ch)*int64(p.rows)+int64(p.offset.Y))*sw, sh*int64(cw))
	case p.rows == 0:
		p.rows = cells((int64(cw)*int64(p.cols)+int64(p.offset.X))*sh, sw*int64(ch))
	}

	g := &e.scr.gfx
	i := -1
	if p.id != 0 {
		i = slices.IndexFunc(g.placements, func(old *placement) bool { return old.img == im && old.id == p.id })
	}
	if i >= 0 {
		g.placements[i] = p
	} else {
		g.addPlacement(p)
	}

	if o.DoNotMoveCursor {
		return nil
	}
	x, y = p.pos.X+p.cols, p.pos.Y+p.rows-1
	if x >= e.scr.Width() {
		x, y = 0, y+1
	}
	if bottom := e.scr.scroll.Max.Y - 1; y > bottom {
		// Scroll to get the end of the image to the bottom. Like kitty, leave
		// the cursor below the region if the image ends there.
		e.scrollUp(y - bottom)
		y = min(y, e.scr.Height()-1)
	}
	e.setCursor(x, y)
	return nil
}

// scrollUp scrolls the screen up by n lines, which can be more than there are
// in the scroll region. The placements only move by the height of the region
// when it scrolls, so it moves the rest by hand.
func (e *Emulator) scrollUp(n int) {
	k := min(n, e.scr.scroll.Dy())
	e.scr.ScrollUp(k)
	e.scr.scrollPlacements(e.scr.scroll.Min.Y, k-n)
}

// cells returns a divided by b, rounded up, in cells.
func cells(a, b int64) int {
	return int(min((a+b-1)/b, maxCells))
}

// deleteImages handles a command that deletes placements and images.
func (e *Emulator) deleteImages(o *kitty.Options) {
	e.upload = nil
	g := &e.scr.gfx
	var sel func(*kimage) bool // the images the command is for
	var match func(*placement) bool
	pid := o.PlacementID
	pt := image.Pt(o.X-1, o.Y-1)
	switch d := cmp.Or(o.Delete, kitty.DeleteAll); d {
	case kitty.DeleteAll:
		match = func(*placement) bool { return true }
	case kitty.DeleteID, kitty.DeleteNumber:
		im := g.images[o.ID]
		if d == kitty.DeleteNumber {
			im = g.byNumber(o.Number)
		}
		sel = func(x *kimage) bool { return x == im }
	case kitty.DeleteRange:
		pid = 0
		sel = func(x *kimage) bool { return x.id != 0 && o.X <= x.id && x.id <= o.Y }
	case kitty.DeleteCursor, kitty.DeleteCell, kitty.DeleteCellZ:
		if d == kitty.DeleteCursor {
			pt = e.scr.cur.Position
		}
		match = func(p *placement) bool { return pt.In(p.bounds()) && (d != kitty.DeleteCellZ || p.z == o.Z) }
	case kitty.DeleteColumn:
		match = func(p *placement) bool { return p.pos.X <= pt.X && pt.X < p.pos.X+p.cols }
	case kitty.DeleteRow:
		match = func(p *placement) bool { return p.pos.Y <= pt.Y && pt.Y < p.pos.Y+p.rows }
	case kitty.DeleteZ:
		match = func(p *placement) bool { return p.z == o.Z }
	default:
		return
	}
	if sel != nil {
		match = func(p *placement) bool { return sel(p.img) && (pid == 0 || p.id == pid) }
	}
	g.removePlacements(match, o.DeleteResources)
	if sel != nil && pid == 0 && o.DeleteResources {
		for _, im := range g.images {
			if im.refs == 0 && sel(im) {
				g.free(im)
			}
		}
	}
}
