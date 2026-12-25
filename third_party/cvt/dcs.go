package cvt

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"image/color"
	"strconv"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// handleDcs handles a DCS escape sequence.
func (e *Emulator) handleDcs(cmd ansi.Cmd, params ansi.Params, data []byte) {
	e.flushGrapheme() // Flush any pending grapheme before handling DCS sequences.
	if e.sixelData != nil {
		data = e.sixelData
	}
	if !e.handlers.handleDcs(cmd, params, data) {
		e.logf("unhandled sequence: DCS %q %q", paramsString(cmd, params), data)
	}
}

// handleApc handles an APC escape sequence.
func (e *Emulator) handleApc(data []byte) {
	e.flushGrapheme() // Flush any pending grapheme before handling APC sequences.
	if !e.handlers.handleApc(data) {
		e.logf("unhandled sequence: APC %q", data)
	}
}

// handleSos handles an SOS escape sequence.
func (e *Emulator) handleSos(data []byte) {
	e.flushGrapheme() // Flush any pending grapheme before handling SOS sequences.
	if !e.handlers.handleSos(data) {
		e.logf("unhandled sequence: SOS %q", data)
	}
}

// handlePm handles a PM escape sequence.
func (e *Emulator) handlePm(data []byte) {
	e.flushGrapheme() // Flush any pending grapheme before handling PM sequences.
	if !e.handlers.handlePm(data) {
		e.logf("unhandled sequence: PM %q", data)
	}
}

// handleRequestStatusString replies to a Request Status String [ansi.DECRQSS]
// with the setting named by data, as the sequence that would set it. Like
// xterm, the reply starts with 1 for a valid request and 0 for an invalid one.
func (e *Emulator) handleRequestStatusString(data []byte) {
	reply := []byte("\x1bP1$r")
	switch string(data) {
	case "m":
		reply = appendSgr(reply, &e.scr.cur.Pen)
		reply = append(reply, 'm')
	case "r":
		reply = appendRange(reply, e.scr.scroll.Min.Y+1, e.scr.scroll.Max.Y)
		reply = append(reply, 'r')
	case "s":
		reply = appendRange(reply, e.scr.scroll.Min.X+1, e.scr.scroll.Max.X)
		reply = append(reply, 's')
	case " q":
		// Style 1 is a blinking block, 2 a steady one, and so on.
		n := int64(e.scr.cur.Style)*2 + 1
		if e.scr.cur.Steady {
			n++
		}
		reply = strconv.AppendInt(reply, n, 10)
		reply = append(reply, " q"...)
	case "*x":
		if e.rectExtent {
			reply = append(reply, "2*x"...)
		} else {
			reply = append(reply, "0*x"...)
		}
	default:
		reply[2] = '0'
	}
	reply = append(reply, "\x1b\\"...)
	_, _ = e.pw.Write(reply)
}

// appendSgr appends the parameters that set pen from scratch, in the order
// xterm reports them. Underline styles other than single and double use
// sub-parameters, as in 4:3, and the underline color is 58.
func appendSgr(b []byte, pen *uv.Style) []byte {
	b = append(b, '0')
	if pen.Attrs&uv.AttrBold != 0 {
		b = append(b, ";1"...)
	}
	switch pen.Underline {
	case uv.UnderlineSingle:
		b = append(b, ";4"...)
	case uv.UnderlineCurly, uv.UnderlineDotted, uv.UnderlineDashed:
		b = append(b, ";4:"...)
		b = strconv.AppendInt(b, int64(pen.Underline), 10)
	}
	if pen.Attrs&(uv.AttrBlink|uv.AttrRapidBlink) != 0 {
		b = append(b, ";5"...)
	}
	if pen.Attrs&uv.AttrReverse != 0 {
		b = append(b, ";7"...)
	}
	if pen.Attrs&uv.AttrConceal != 0 {
		b = append(b, ";8"...)
	}
	if pen.Attrs&uv.AttrFaint != 0 {
		b = append(b, ";2"...)
	}
	if pen.Attrs&uv.AttrItalic != 0 {
		b = append(b, ";3"...)
	}
	if pen.Attrs&uv.AttrStrikethrough != 0 {
		b = append(b, ";9"...)
	}
	if pen.Underline == uv.UnderlineDouble {
		b = append(b, ";21"...)
	}
	b = appendSgrColor(b, 38, pen.Fg)
	b = appendSgrColor(b, 48, pen.Bg)
	return appendSgrColor(b, 58, pen.UnderlineColor)
}

// appendSgrColor appends the parameters that set c, where ext is 38 for the
// foreground, 48 for the background, or 58 for the underline color. Like
// xterm, the 16 basic colors use their own parameters and the rest use
// sub-parameters. A transparent color, which xterm has no parameters for, is
// left out.
func appendSgrColor(b []byte, ext int, c color.Color) []byte {
	if c == nil {
		return b
	}
	if _, _, _, a := c.RGBA(); a == 0 {
		return b
	}
	b = append(b, ';')
	n := -1
	switch c := c.(type) {
	case ansi.BasicColor:
		n = int(c)
	case ansi.IndexedColor:
		n = int(c)
	}
	if ext != 58 && n >= 0 && n < 16 {
		// 30-37 and 40-47, or 90-97 and 100-107 for the bright colors.
		base := ext - 8
		if n >= 8 {
			base += 52
		}
		return strconv.AppendInt(b, int64(base+n), 10)
	}
	b = strconv.AppendInt(b, int64(ext), 10)
	if n >= 0 {
		b = append(b, ":5:"...)
		return strconv.AppendInt(b, int64(n), 10)
	}
	r, g, bl, _ := c.RGBA()
	b = append(b, ":2::"...)
	b = strconv.AppendInt(b, int64(r>>8), 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, int64(g>>8), 10)
	b = append(b, ':')
	return strconv.AppendInt(b, int64(bl>>8), 10)
}

// appendRange appends lo and hi separated by a semicolon.
func appendRange(b []byte, lo, hi int) []byte {
	b = strconv.AppendInt(b, int64(lo), 10)
	b = append(b, ';')
	return strconv.AppendInt(b, int64(hi), 10)
}

// termcaps are the capabilities XTGETTCAP reports. An empty value marks a
// boolean capability, which is answered without a value.
var termcaps = map[string]string{
	"TN":     "xterm-256color",
	"name":   "xterm-256color",
	"Co":     "256",
	"colors": "256",
	"RGB":    "8/8/8",
	"bce":    "",
	"Smulx":  "\x1b[4:%p1%dm",
	"Setulc": "\x1b[58:2::%p1%{65536}%/%d:%p1%{256}%/%{255}%&%d:%p1%{255}%&%d%;m",
	"Ss":     "\x1b[%p1%d q",
	"Se":     "\x1b[0 q",
	"Ms":     "\x1b]52;%p1%s;%p2%s\a",
}

// handleXtgettcap handles XTGETTCAP, replying with the capabilities named in
// the hex-encoded, semicolon-separated list data. Like xterm, it stops at the
// first name it can't answer, and the reply is valid only if the first name
// is. A name after a valid one leaves a trailing semicolon in the reply.
func (e *Emulator) handleXtgettcap(data []byte) {
	var pt []byte
	for i, name := range bytes.Split(data, []byte{';'}) {
		if i > 0 {
			pt = append(pt, ';')
		}
		decoded, err := hex.DecodeString(string(name))
		value, ok := termcaps[string(decoded)]
		if string(decoded) == "Ms" && e.cb.WriteClipboard == nil {
			// Like DA1, it claims clipboard access only when the host handles it.
			ok = false
		}
		if err != nil || !ok {
			break
		}
		pt = append(pt, name...)
		if value != "" {
			pt = fmt.Appendf(pt, "=%X", value)
		}
	}
	status := '0'
	if len(pt) > 0 {
		status = '1'
	}
	_, _ = fmt.Fprintf(e.pw, "\x1bP%c+r%s\x1b\\", status, pt)
}
