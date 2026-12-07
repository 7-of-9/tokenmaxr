//go:build windows

package ui

// The sheet: what every Windows window of the app draws, the pinned panel,
// the click popup and the main window, in pure Go (no cgo) with
// double-buffered GDI. It has the website's look (owner direction
// 2026-12-04: "the same look & feel as the website; fonts, nav header; stop
// its width jumping around"): the black navigation bar with the icon,
// "tokenmaxr / MACHINE" in Courier Prime and the dashboard and log as
// buttons; under it the status, the provider table and the action rows in
// Space Mono on the site's ground. Both fonts are the site's own files,
// carried in the binary (fonts/, SIL Open Font License) and loaded for this
// process only.
//
// The sheet's width is fixed (tray.StyledCols characters of the text font)
// and the provider table's cells are drawn at fixed columns, so nothing
// moves when a figure or an age grows. The rows are the model's
// (tray.Styled) and their geometry is tray.Metrics, so hit-testing is the
// model's; the navigation bar's buttons are the sheet's own (pillAt).

import (
	_ "embed"
	"math"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

//go:embed fonts/SpaceMono.ttf
var spaceMonoTTF []byte

//go:embed fonts/CourierPrime.ttf
var courierPrimeTTF []byte

// The faces: the site's text and title fonts, and the system's for what
// those two do not hold (the dots, the disclosure marks, other scripts).
const (
	faceText   = "Space Mono"
	faceTitle  = "Courier Prime"
	faceSymbol = "Segoe UI Symbol"
	faceOther  = "Segoe UI"
	faceSpare  = "Consolas" // the text and title face when the site's did not load
)

var (
	fontsOnce   sync.Once
	fontsLoaded bool
)

// loadFonts gives this process the site's two fonts. They are never
// installed: the system forgets them when the app exits.
func loadFonts() bool {
	fontsOnce.Do(func() {
		if pAddFontMemResourceEx.Find() != nil {
			return
		}
		ok := true
		for _, b := range [][]byte{spaceMonoTTF, courierPrimeTTF} {
			var n uint32
			h, _, _ := pAddFontMemResourceEx.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, uintptr(unsafe.Pointer(&n)))
			ok = ok && h != 0 && n > 0
		}
		fontsLoaded = ok
	})
	return fontsLoaded
}

// face is one font at the sheet's DPI: its cell height and ascent.
type face struct {
	h              uintptr
	height, ascent int32
}

// pillBox is a navigation button where it is drawn.
type pillBox struct {
	tray.Pill
	r rect
}

// sheet is one window's drawing state. It belongs to the window's thread.
// noClose leaves out the × (the main window closes from its title bar);
// framed draws the pane's own border (the borderless panel and popup).
type sheet struct {
	noClose bool
	framed  bool
	dpi     uint32
	// text is the rows' font, small the buttons', labels' and build line's,
	// title the navigation bar's (titleSmall when a long machine name needs
	// the room); symbol, dot and other draw what those do not hold; icon is
	// a held reset's arrow.
	text, small, title, titleSmall, symbol, dot, other, icon face
	// brand are the header icons (tray.BrandIcon), green and red, at
	// brandSize px.
	brand     [2]uintptr
	brandSize int32
	m         tray.Metrics
	closeSize int32
	// bandH is the navigation bar's height.
	bandH  int32
	width  int32
	height int32
	// wide is the width the owner dragged the window to (its client area,
	// in px at wideDPI; 0: the default, tray.StyledCols characters); the
	// main window only.
	wide    int32
	wideDPI uint32
	// apiW, fableW, weeklyW and resetsW are the account rows' columns,
	// measured for each paint (accountColumns).
	apiW, fableW, weeklyW, resetsW int32
	// cells are the account rows' cells where they were last drawn, for a
	// click on one and its note on hover; tip is the cell under the mouse
	// (tipAt), whose note shows once tipOn.
	cells []cellBox
	tip   cellBox
	tipOn bool
	// hot is the cell under the mouse that a click would run: it is lit
	// alone, not its row (hoverAt).
	hot rect
	// row is the index of the row paintRow is drawing, among those drawn.
	row int
	// pills are the navigation bar's buttons, sel the row or button under
	// the mouse or keyboard.
	pills []pillBox
	sel   tray.Action
}

// cellBox is an account row's cell where it was drawn: what a click on it
// does and its note.
type cellBox struct {
	r   rect
	act tray.Action
	tip string
}

// scale is v at 96 DPI in the sheet's DPI.
func (s *sheet) scale(v int32) int32 { return int32(int64(v) * int64(s.dpi) / 96) }

// style turns the model's rows into the sheet's: the rows it draws, with
// the rows that became the navigation bar's buttons taken out (sel is the
// highlighted row or button).
func (s *sheet) style(lines []tray.PanelLine, sel tray.Action) []tray.PanelLine {
	rows, pills := tray.Styled(lines)
	s.pills = s.pills[:0]
	for _, p := range pills {
		s.pills = append(s.pills, pillBox{Pill: p})
	}
	s.sel = sel
	return rows
}

// closeRect is the ×, at the navigation bar's right end.
func (s *sheet) closeRect() rect {
	top := (s.bandH - s.closeSize) / 2
	right := s.width - s.scale(12)
	return rect{right - s.closeSize, top, right, top + s.closeSize}
}

func (s *sheet) inClose(x, y int32) bool {
	if s.noClose {
		return false
	}
	c := s.closeRect()
	return x >= c.Left && x < c.Right && y >= c.Top && y < c.Bottom
}

// pillAt is the navigation button under x, y (tray.ActNone: none).
func (s *sheet) pillAt(x, y int32) tray.Action {
	for _, p := range s.pills {
		if x >= p.r.Left && x < p.r.Right && y >= p.r.Top && y < p.r.Bottom {
			return p.Action
		}
	}
	return tray.ActNone
}

// clickAt is what a click at x, y does: a button, an account row's cell, a
// link or a row.
func (s *sheet) clickAt(rows []tray.PanelLine, x, y int32) tray.Action {
	if a := s.pillAt(x, y); a != tray.ActNone {
		return a
	}
	if c := s.cellAt(x, y); c.act != tray.ActNone {
		return c.act
	}
	return s.m.ClickAt(rows, int(x), int(y))
}

// hoverAt is what the mouse highlights at x, y: a button, an account row's
// cell (lit alone: hot) or an action row.
func (s *sheet) hoverAt(rows []tray.PanelLine, x, y int32) tray.Action {
	s.hot = rect{}
	if a := s.pillAt(x, y); a != tray.ActNone {
		return a
	}
	if c := s.cellAt(x, y); c.act != tray.ActNone {
		s.hot = c.r
		return c.act
	}
	return s.m.HoverAt(rows, int(y))
}

// cellAt is the account row's cell under x, y (an empty one: none).
func (s *sheet) cellAt(x, y int32) cellBox {
	for _, c := range s.cells {
		if x >= c.r.Left && x < c.r.Right && y >= c.r.Top && y < c.r.Bottom {
			return c
		}
	}
	return cellBox{}
}

// tipDelay is how long the mouse rests on a cell before its note shows.
const tipDelay = 450 * time.Millisecond

// tipAt follows the mouse at x, y for the cells' notes: onto a cell with a
// note, the note shows after tipDelay (timerTip, showTip); off it, at once
// gone. It reports whether a note that showed went (a repaint is due).
func (s *sheet) tipAt(hwnd uintptr, x, y int32) bool {
	c := s.cellAt(x, y)
	if c.tip == s.tip.tip && c.r == s.tip.r {
		return false
	}
	was := s.tipOn
	s.tip, s.tipOn = c, false
	pKillTimer.Call(hwnd, timerTip)
	if c.tip != "" {
		pSetTimer.Call(hwnd, timerTip, uintptr(tipDelay/time.Millisecond), 0)
	}
	return was
}

// showTip shows the note of the cell under the mouse (timerTip).
func (s *sheet) showTip(hwnd uintptr) {
	pKillTimer.Call(hwnd, timerTip)
	if s.tip.tip != "" && !s.tipOn {
		s.tipOn = true
		pInvalidateRect.Call(hwnd, 0, 0)
	}
}

// hideTip takes the note away (the mouse left, or clicked).
func (s *sheet) hideTip(hwnd uintptr) {
	pKillTimer.Call(hwnd, timerTip)
	was := s.tipOn
	s.tip, s.tipOn = cellBox{}, false
	if was {
		pInvalidateRect.Call(hwnd, 0, 0)
	}
}

// nav moves the keyboard's highlight: through the buttons, then the rows.
func (s *sheet) nav(rows []tray.PanelLine, sel tray.Action, dir int) tray.Action {
	all := make([]tray.PanelLine, 0, len(s.pills)+len(rows))
	for _, p := range s.pills {
		all = append(all, tray.PanelLine{Kind: tray.LineAction, Action: p.Action})
	}
	return tray.PopupNav(append(all, rows...), sel, dir)
}

// free releases the fonts and icons (the window is gone).
func (s *sheet) free() {
	s.freeFonts()
	s.freeBrand()
	s.dpi, s.width, s.height = 0, 0, 0
}

func (s *sheet) freeFonts() {
	for _, f := range []*face{&s.text, &s.small, &s.title, &s.titleSmall, &s.symbol, &s.dot, &s.other, &s.icon} {
		if f.h != 0 {
			pDeleteObject.Call(f.h)
		}
		*f = face{}
	}
}

func (s *sheet) freeBrand() {
	for i, h := range s.brand {
		if h != 0 {
			pDestroyIcon.Call(h)
		}
		s.brand[i] = 0
	}
	s.brandSize = 0
}

// brandIcon is the header icon for the heading's kind at size px.
func (s *sheet) brandIcon(kind tray.LineKind, size int32) uintptr {
	if size != s.brandSize {
		s.freeBrand()
		for i, c := range []tray.Color{tray.Green, tray.Red} {
			b := tray.BrandDIB(c, int(size))
			s.brand[i], _, _ = pCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 1, 0x00030000,
				uintptr(size), uintptr(size), 0)
		}
		s.brandSize = size
	}
	if kind == tray.LineError {
		return s.brand[1]
	}
	return s.brand[0]
}

// makeFace creates name at px (96 DPI) and weight, and measures it.
func (s *sheet) makeFace(hdc uintptr, name string, px int32, weight uintptr) face {
	const defaultCharset, outTTPrecis, clearType = 1, 4, 5
	n, _ := windows.UTF16PtrFromString(name)
	h, _, _ := pCreateFontW.Call(uintptr(-s.scale(px)), 0, 0, 0, weight, 0, 0, 0,
		defaultCharset, outTTPrecis, 0, clearType, 0, uintptr(unsafe.Pointer(n)))
	f := face{h: h}
	old, _, _ := pSelectObject.Call(hdc, h)
	var tm [16]int32 // TEXTMETRICW: tmHeight, tmAscent, ... (60 bytes)
	if r, _, _ := pGetTextMetricsW.Call(hdc, uintptr(unsafe.Pointer(&tm[0]))); r != 0 {
		f.height, f.ascent = tm[0], tm[1]
	} else {
		f.height = textExtent(hdc, "M").CY
		f.ascent = f.height * 4 / 5
	}
	pSelectObject.Call(hdc, old)
	return f
}

// measure sets the fonts and metrics for the window's DPI, the sheet's
// size for rows (style's) and where the navigation buttons go. The width
// never depends on the rows. It reports whether the size changed.
func (s *sheet) measure(hwnd uintptr, rows []tray.PanelLine) bool {
	hdc, _, _ := pGetDC.Call(hwnd)
	if dpi := windowDPI(hwnd); dpi != s.dpi || s.text.h == 0 {
		s.freeFonts()
		s.dpi = dpi
		text, title := faceText, faceTitle
		if !loadFonts() {
			text, title = faceSpare, faceSpare
		}
		const normal, bold = 400, 700
		s.text = s.makeFace(hdc, text, 13, normal)
		s.small = s.makeFace(hdc, text, 11, normal)
		s.title = s.makeFace(hdc, title, 20, bold)
		s.titleSmall = s.makeFace(hdc, title, 17, bold)
		s.symbol = s.makeFace(hdc, faceSymbol, 13, normal)
		s.dot = s.makeFace(hdc, faceSymbol, 9, normal)
		s.other = s.makeFace(hdc, faceOther, 13, normal)
		s.icon = s.makeFace(hdc, faceSymbol, 16, bold)
	}
	old, _, _ := pSelectObject.Call(hdc, s.text.h)
	// The monospace advance: the table's columns, and the column under the
	// pointer (links).
	charW := float64(textExtent(hdc, "0000000000").CX) / 10
	lineH := s.text.height + s.scale(4)
	pad := s.scale(20)
	s.bandH = s.scale(54)
	// The first row is the bar, which starts at the sheet's top edge, and
	// the air under it.
	s.m = tray.Metrics{Pad: int(pad), LineH: int(lineH), RuleH: int(s.scale(17)), ActionH: int(lineH + s.scale(8)),
		CharW: charW, Nav: int(s.bandH + s.scale(14) - pad), SubH: int(s.small.height)}
	s.closeSize = lineH
	w, h := 2*pad+int32(math.Ceil(charW*tray.StyledCols)), int32(s.m.Height(rows))
	if s.wide > 0 && s.wideDPI > 0 {
		w = max(int32(int64(s.wide)*int64(s.dpi)/int64(s.wideDPI)), s.minWidth())
	}
	resized := w != s.width || h != s.height
	s.width, s.height = w, h

	// The buttons, from the bar's right end (left of the ×).
	right := w - pad
	if !s.noClose {
		right = s.closeRect().Left - s.scale(10)
	}
	pSelectObject.Call(hdc, s.small.h)
	ph := s.small.height + 2*s.scale(5)
	for i := len(s.pills) - 1; i >= 0; i-- {
		pw := textExtent(hdc, s.pills[i].Text).CX + 2*s.scale(10)
		top := (s.bandH - ph) / 2
		s.pills[i].r = rect{right - pw, top, right, top + ph}
		right -= pw + s.scale(8)
	}
	pSelectObject.Call(hdc, old)
	pReleaseDC.Call(hwnd, hdc)
	return resized
}

// inFace reports whether f's own font draws r: the site's two fonts hold
// Latin text and little else.
func (s *sheet) inFace(f face, r rune) bool {
	if f.h != s.text.h && f.h != s.small.h && f.h != s.title.h && f.h != s.titleSmall.h {
		return true
	}
	switch {
	case r < 0x0250:
		return true
	case r == '…', r == '‹', r == '›', r == '–', r == '—', r == '‘', r == '’', r == '“', r == '”':
		return true
	case r == '→':
		return f.h == s.text.h || f.h == s.small.h
	}
	return false
}

// run draws str at x with f's top at top (or only measures it), and
// returns its width. What f does not hold is drawn in the symbol face
// (arrows, shapes) or the system's text face, on f's baseline.
func (s *sheet) run(hdc uintptr, f face, x, top int32, str string, col uintptr, draw bool) int32 {
	start := x
	rs := []rune(str)
	for i := 0; i < len(rs); {
		use := f
		if !s.inFace(f, rs[i]) {
			use = s.other
			if rs[i] >= 0x2190 && rs[i] < 0x2c00 {
				use = s.symbol
			}
		}
		j := i + 1
		for j < len(rs) {
			next := f
			if !s.inFace(f, rs[j]) {
				next = s.other
				if rs[j] >= 0x2190 && rs[j] < 0x2c00 {
					next = s.symbol
				}
			}
			if next.h != use.h {
				break
			}
			j++
		}
		part := string(rs[i:j])
		pSelectObject.Call(hdc, use.h)
		if draw {
			textOut(hdc, x, top+f.ascent-use.ascent, part, col)
		}
		x += textExtent(hdc, part).CX
		i = j
	}
	return x - start
}

// out draws str and returns its width.
func (s *sheet) out(hdc uintptr, f face, x, top int32, str string, col uintptr) int32 {
	return s.run(hdc, f, x, top, str, col, true)
}

// span is str's width in f.
func (s *sheet) span(hdc uintptr, f face, str string) int32 {
	return s.run(hdc, f, 0, 0, str, 0, false)
}

// outRight draws str ending at right.
func (s *sheet) outRight(hdc uintptr, f face, right, top int32, str string, col uintptr) int32 {
	w := s.span(hdc, f, str)
	s.out(hdc, f, right-w, top, str, col)
	return w
}

// fit is str cut to fit w in f, the cut marked with an ellipsis.
func (s *sheet) fit(hdc uintptr, f face, str string, w int32) string {
	if w <= 0 {
		return ""
	}
	if s.span(hdc, f, str) <= w {
		return str
	}
	rs := []rune(str)
	for n := len(rs) - 1; n > 0; n-- {
		if cut := strings.TrimRight(string(rs[:n]), " ") + "…"; s.span(hdc, f, cut) <= w {
			return cut
		}
	}
	return ""
}

// round fills a rounded rectangle, with a one-pixel border.
func (s *sheet) round(hdc uintptr, r rect, radius int32, border, inside uintptr) {
	pen, _, _ := pCreatePen.Call(0, 1, border)
	br, _, _ := pCreateSolidBrush.Call(inside)
	oldPen, _, _ := pSelectObject.Call(hdc, pen)
	oldBr, _, _ := pSelectObject.Call(hdc, br)
	pRoundRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(2*radius), uintptr(2*radius))
	pSelectObject.Call(hdc, oldPen)
	pSelectObject.Call(hdc, oldBr)
	pDeleteObject.Call(pen)
	pDeleteObject.Call(br)
}

// hasLinks reports whether a line has a link to draw.
func hasLinks(l tray.PanelLine) bool {
	for _, ln := range l.Links {
		if ln.Action != tray.ActNone {
			return true
		}
	}
	return false
}

// lineColors are a row's text and accent colours.
func lineColors(l tray.PanelLine) (text, accent uintptr) {
	switch l.Kind {
	case tray.LineOK:
		return colInk, colAccent
	case tray.LineError:
		return colInk, colError
	case tray.LineDim:
		return colMuted, colAccent
	case tray.LineAction:
		if l.Selected {
			return colHot, colAccent
		}
		return colAction, colAccent
	case tray.LineActionOff:
		return colOff, colOff
	case tray.LineArmed:
		if l.Selected {
			return colArmedHot, colAccent
		}
		return colError, colAccent
	}
	return colInk, colAccent
}

// paint draws rows (style's) off screen, then copies them in one go (no
// flicker).
func (s *sheet) paint(hwnd uintptr, rows []tray.PanelLine) {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var cr rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w, h := cr.Right, cr.Bottom
	if w <= 0 || h <= 0 || s.text.h == 0 {
		return
	}
	mem, _, _ := pCreateCompatibleDC.Call(hdc)
	bmp, _, _ := pCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := pSelectObject.Call(mem, bmp)
	oldFont, _, _ := pSelectObject.Call(mem, s.text.h)
	pSetBkMode.Call(mem, bkTransparent)

	// The ground; a borderless sheet has the /projects tiles'
	// grey-and-green double border.
	one := max(1, s.scale(1))
	edge := int32(0)
	if s.framed {
		edge = 2 * one
		fill(mem, rect{0, 0, w, h}, colBorder)
		fill(mem, rect{one, one, w - one, h - one}, colInner)
	}
	fill(mem, rect{edge, edge, w - edge, h - edge}, colBg)

	pad := int32(s.m.Pad)
	x0, x1 := pad, w-pad
	col := func(n int) int32 { return x0 + int32(float64(n)*s.m.CharW) }
	s.accountColumns(mem, rows)
	s.cells = s.cells[:0]
	head := tray.LineOK
	y := pad
	for i, l := range rows {
		s.row = i
		rowH := int32(s.m.RowH(l))
		switch {
		case i == 0 && l.Header && (l.Kind == tray.LineOK || l.Kind == tray.LineError):
			head = l.Kind
			s.paintBar(mem, l, w, edge)
		case l.Kind == tray.LineRule:
			mid := y + rowH/2
			fill(mem, rect{x0, mid, x1, mid + one}, colRule)
		default:
			if l.Selected && !(s.hot.Bottom > y && s.hot.Top < y+rowH) {
				in := s.scale(8)
				s.round(mem, rect{x0 - in, y, x1 + in, y + rowH}, s.scale(6), colHover, colHover)
			}
			s.paintRow(mem, l, y, rowH, x0, x1, col, head)
		}
		y += rowH
	}
	s.paintTip(mem, w, h)

	pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), mem, 0, 0, srcCopy)
	pSelectObject.Call(mem, oldFont)
	pSelectObject.Call(mem, oldBmp)
	pDeleteObject.Call(bmp)
	pDeleteDC.Call(mem)
}

// paintBar draws the navigation bar: the icon (its dot the status), the
// product's name and the machine as the website's "d0m1 / tokens", and the
// buttons at its right end (then the ×).
func (s *sheet) paintBar(hdc uintptr, l tray.PanelLine, w, edge int32) {
	one := max(1, s.scale(1))
	fill(hdc, rect{edge, edge, w - edge, s.bandH}, colBand)
	fill(hdc, rect{edge, s.bandH, w - edge, s.bandH + one}, colBandLine)

	limit := w - int32(s.m.Pad)
	if !s.noClose {
		c := s.closeRect()
		xs := s.span(hdc, s.text, "×")
		s.out(hdc, s.text, c.Left+(c.Right-c.Left-xs)/2, c.Top+(c.Bottom-c.Top-s.text.height)/2, "×", colMuted)
		limit = c.Left - s.scale(10)
	}
	for _, p := range s.pills {
		border, inside, ink := colPillLine, colBand, colPill
		if p.Action == s.sel {
			border, inside, ink = colTitle, colPillHot, colTitle
		}
		s.round(hdc, p.r, s.scale(6), border, inside)
		tw := s.span(hdc, s.small, p.Text)
		s.out(hdc, s.small, p.r.Left+(p.r.Right-p.r.Left-tw)/2, p.r.Top+(p.r.Bottom-p.r.Top-s.small.height)/2, p.Text, ink)
	}
	if len(s.pills) > 0 {
		limit = s.pills[0].r.Left - s.scale(14)
	}

	size := s.scale(26)
	x := int32(s.m.Pad)
	const diNormal = 3
	pDrawIconEx.Call(hdc, uintptr(x), uintptr((s.bandH-size)/2), s.brandIcon(l.Kind, size), uintptr(size), uintptr(size), 0, 0, diNormal)
	x += size + s.scale(12)
	text, n := tray.HeadingText(l)
	r := []rune(text)
	n = min(n, len(r))
	name, machine := string(r[:n]), strings.TrimPrefix(string(r[n:]), " · ")
	if n == 0 {
		name, machine = machine, ""
	}
	const sep = " / "
	// A title too long for the bar is set smaller before it is cut.
	f := s.title
	if machine != "" && s.span(hdc, f, name+sep+machine) > limit-x {
		f = s.titleSmall
	}
	top := (s.bandH - f.height) / 2
	x += s.out(hdc, f, x, top, s.fit(hdc, f, name, limit-x), colTitle)
	if machine != "" {
		if room := limit - x - s.span(hdc, f, sep); room > 0 {
			if m := s.fit(hdc, f, machine, room); m != "" {
				x += s.out(hdc, f, x, top, sep, colSep)
				s.out(hdc, f, x, top, m, colCrumb)
			}
		}
	}
}

// paintRow draws one row under the bar. col is the x of a character column
// of the table; head the heading's kind (the status dot's colour).
func (s *sheet) paintRow(hdc uintptr, l tray.PanelLine, y, rowH, x0, x1 int32, col func(int) int32, head tray.LineKind) {
	mid := func(f face) int32 { return y + (rowH-f.height)/2 }
	// wcol is a column of the provider table, placed in proportion to the
	// sheet's width (the window can be made wider).
	wcol := func(n int) int32 { return x0 + int32(float64(n)/tray.StyledCols*float64(x1-x0)) }
	ink, accent := lineColors(l)
	switch l.Row {
	case tray.RowStatus:
		dot := colAccent
		if head == tray.LineError {
			dot = colError
		}
		s.out(hdc, s.symbol, x0, mid(s.symbol), "●", dot)
		s.out(hdc, s.text, col(2), mid(s.text), s.fit(hdc, s.text, l.Text, x1-col(2)), colInk)
		return
	case tray.RowHead:
		top := y + rowH - s.small.height
		s.out(hdc, s.small, wcol(tray.StyledAgeCol), top, l.Cells[1], colOff)
		s.outRight(hdc, s.small, wcol(tray.StyledDayEnd), top, l.Cells[3], colOff)
		s.outRight(hdc, s.small, x1, top, l.Cells[4], colOff)
		return
	case tray.RowProvider:
		// An event older than an hour is recessive: its age and figures gray.
		fresh := func(c uintptr) uintptr {
			if l.Quiet {
				return colMuted
			}
			return c
		}
		figure := func(text string, c uintptr) uintptr {
			if text == "0" {
				return colOff
			}
			return fresh(c)
		}
		top := mid(s.text)
		s.out(hdc, s.dot, x0+s.scale(1), mid(s.dot), "●", providerColor(l.Key))
		x := col(2) + s.out(hdc, s.text, col(2), top, l.Cells[0], colInk)
		switch l.Fold {
		case tray.FoldOpen:
			s.out(hdc, s.symbol, x+s.scale(6), mid(s.symbol), "▾", colMuted)
		case tray.FoldClosed:
			s.out(hdc, s.symbol, x+s.scale(6), mid(s.symbol), "▸", colMuted)
		}
		s.out(hdc, s.text, wcol(tray.StyledAgeCol), top, l.Cells[1], fresh(colInk))
		s.outRight(hdc, s.text, wcol(tray.StyledLatestEnd), top, l.Cells[2], fresh(colAccent))
		s.outRight(hdc, s.text, wcol(tray.StyledDayEnd), top, l.Cells[3], figure(l.Cells[3], colInk))
		s.outRight(hdc, s.text, x1, top, l.Cells[4], figure(l.Cells[4], colInk))
		return
	case tray.RowAccount:
		// One line (owner direction 2026-12-05): the payer's tag and the
		// name, then the API cell and the resets cell in columns as wide as
		// the widest of the rows (owner direction 2026-12-07: two cells, one
		// per sign-in). The resets are a purple reset icon and Fable's count,
		// then a green one and the rest's, each in a column of its own so the
		// counts line up. A Tall row has, under each cell, the machines whose
		// Chrome its figures come from, in small type (owner direction
		// 2026-12-07: "The machine name just underneath them in small type").
		lineH := rowH
		if l.Tall {
			lineH -= s.small.height
		}
		top := y + (lineH-s.text.height)/2
		gap := s.scale(26)
		right := x1
		fable, weekly := l.Chips[tray.ChipFable], l.Chips[tray.ChipWeekly]
		if weekly.Text != "" {
			s.drawChip(hdc, weekly, right, top, y, rowH, lineH)
			s.drawSub(hdc, weekly.Sub, right, top, s.resetsW)
		}
		if fable.Text != "" && weekly.Tone != tray.ChipAsk {
			s.drawChip(hdc, fable, right-s.weeklyW-s.scale(iconGap), top, y, rowH, lineH)
		}
		if s.resetsW > 0 {
			right -= s.resetsW + gap
		}
		if a := l.Chips[tray.ChipAPI]; a.Text != "" {
			s.drawChip(hdc, a, right, top, y, rowH, lineH)
			s.drawSub(hdc, a.Sub, right, top, s.apiW)
		}
		if s.apiW > 0 {
			right -= s.apiW + gap
		}
		x := col(4)
		if p := l.Chips[tray.ChipPayer]; p.Text != "" {
			x += s.tag(hdc, x, top, p)
		}
		s.drawName(hdc, l, x, right, top, y, rowH, ink)
		return
	case tray.RowFoot:
		s.out(hdc, s.small, x0, mid(s.small), s.fit(hdc, s.small, l.Text, x1-x0), colOff)
		return
	}

	top := mid(s.text)
	text := tray.FoldLabel(l)
	r := []rune(text)
	x := x0
	switch {
	case l.HiEnd > l.Hi && l.Hi >= 0 && l.HiEnd <= len(r):
		// A span in the accent ("copied").
		x += s.out(hdc, s.text, x, top, string(r[:l.Hi]), ink)
		x += s.out(hdc, s.text, x, top, string(r[l.Hi:l.HiEnd]), accent)
		x += s.out(hdc, s.text, x, top, string(r[l.HiEnd:]), ink)
	case l.Kind == tray.LineDim && hasLinks(l):
		// The account line's names are links (tray.Link), by character
		// column: the line is never cut.
		at := 0
		for _, ln := range l.Links {
			if ln.Action == tray.ActNone || ln.From < at || ln.To <= ln.From || ln.To > len(r) {
				continue
			}
			x += s.out(hdc, s.text, x, top, string(r[at:ln.From]), ink)
			x += s.out(hdc, s.text, x, top, string(r[ln.From:ln.To]), colLink)
			at = ln.To
		}
		x += s.out(hdc, s.text, x, top, string(r[at:]), ink)
	default:
		x += s.out(hdc, s.text, x, top, s.fit(hdc, s.text, text, x1-x0), ink)
	}
	mark := colMuted
	if l.Selected {
		mark = colHot
	}
	switch l.Fold {
	case tray.FoldOpen:
		s.out(hdc, s.symbol, x+s.scale(6), mid(s.symbol), "▾", mark)
	case tray.FoldClosed:
		s.out(hdc, s.symbol, x+s.scale(6), mid(s.symbol), "▸", mark)
	}
}

// copiedMark follows an account's name just copied.
const copiedMark = "  copied"

// drawName draws an account row's name from x, cut before right: a cell of
// its own when it is an email (l.Copy), lit under the mouse, whose click
// copies the whole address and whose note shows it (owner direction
// 2026-12-07: "make sure I can copy these email addresses easily"); just
// copied, "copied" follows it in green.
func (s *sheet) drawName(hdc uintptr, l tray.PanelLine, x, right, top, y, rowH int32, ink uintptr) {
	room := right - x
	if l.Copied {
		room -= s.span(hdc, s.text, copiedMark)
	}
	name := s.fit(hdc, s.text, l.Cells[0], room)
	w := s.span(hdc, s.text, name)
	act := tray.ActNone
	if l.Copy != "" {
		act = tray.CopyAction(s.row)
	}
	box := rect{x - s.scale(5), y, x + w + s.scale(7), y + rowH}
	if act != tray.ActNone && act == s.sel && box == s.hot {
		s.round(hdc, box, s.scale(6), colHover, colHover)
	}
	s.out(hdc, s.text, x, top, name, ink)
	if l.Copied {
		s.out(hdc, s.text, x+w, top, copiedMark, colAccent)
	}
	if act != tray.ActNone {
		s.cells = append(s.cells, cellBox{r: box, act: act, tip: tray.CopyTip(l.Copy)})
	}
}

// iconGap is the room between the two resets columns, at 96 DPI.
const iconGap = 14

// resetGlyph is a held reset's icon: the page's circular arrow.
const resetGlyph = "↻"

// accountColumns measures the account rows' columns (paintRow's RowAccount):
// the widest API cell, Fable count and other count among the rows, and the
// resets cell, both counts or the sign-in it waits for.
func (s *sheet) accountColumns(hdc uintptr, rows []tray.PanelLine) {
	s.apiW, s.fableW, s.weeklyW, s.resetsW = 0, 0, 0, 0
	ask := int32(0)
	for _, l := range rows {
		if l.Row != tray.RowAccount {
			continue
		}
		if a := l.Chips[tray.ChipAPI]; a.Text != "" {
			s.apiW = max(s.apiW, s.chipW(hdc, a))
		}
		f, w := l.Chips[tray.ChipFable], l.Chips[tray.ChipWeekly]
		if w.Tone == tray.ChipAsk {
			ask = max(ask, s.chipW(hdc, w))
			continue
		}
		if f.Text != "" {
			s.fableW = max(s.fableW, s.chipW(hdc, f))
		}
		if w.Text != "" {
			s.weeklyW = max(s.weeklyW, s.chipW(hdc, w))
		}
	}
	s.resetsW = s.weeklyW
	if s.fableW > 0 {
		s.resetsW += s.fableW + s.scale(iconGap)
	}
	s.resetsW = max(s.resetsW, ask)
	// The machine names under the cells widen their columns, up to
	// subMaxW: a longer one is cut.
	for _, l := range rows {
		if l.Row != tray.RowAccount || !l.Tall {
			continue
		}
		if sub := l.Chips[tray.ChipAPI].Sub; sub != "" {
			s.apiW = max(s.apiW, min(s.span(hdc, s.small, sub), s.subMaxW(hdc)))
		}
		if sub := l.Chips[tray.ChipWeekly].Sub; sub != "" {
			s.resetsW = max(s.resetsW, min(s.span(hdc, s.small, sub), s.subMaxW(hdc)))
		}
	}
}

// subMaxW is the widest a machine name under a cell is drawn: 16 small
// characters, so a long machine name such as STUDIO-WORKSTATION is cut.
func (s *sheet) subMaxW(hdc uintptr) int32 { return 16 * s.span(hdc, s.small, "0") }

// drawSub draws a cell's machine names under it in small type, ending at
// right under the cell whose text's top is top, cut to the column's width w.
func (s *sheet) drawSub(hdc uintptr, sub string, right, top, w int32) {
	if sub == "" {
		return
	}
	text := s.fit(hdc, s.small, sub, max(w, s.subMaxW(hdc)))
	s.outRight(hdc, s.small, right, top+s.text.height-s.scale(1), text, colMuted)
}

// chipText is a cell's text as drawn: a sign-in it waits for points on.
func chipText(c tray.Chip) string {
	if c.Tone == tray.ChipAsk {
		return c.Text + " ›"
	}
	return c.Text
}

// chipW is a cell's width: its icon and its text.
func (s *sheet) chipW(hdc uintptr, c tray.Chip) int32 {
	w := s.span(hdc, s.text, chipText(c))
	if c.Icon == tray.IconReset {
		w += s.span(hdc, s.icon, resetGlyph) + s.scale(3)
	}
	return w
}

// drawChip draws an account row's cell c ending at right, its text's top at
// top, on the row at y (rowH high; its first line lineH high, where the
// icon sits): lit under the mouse when a click on it does something, and
// kept for clicks and its note (cells).
func (s *sheet) drawChip(hdc uintptr, c tray.Chip, right, top, y, rowH, lineH int32) {
	x := right - s.chipW(hdc, c)
	box := rect{x - s.scale(7), y, right + s.scale(7), y + rowH}
	hot := c.Action != tray.ActNone && c.Action == s.sel && box == s.hot
	if hot {
		s.round(hdc, box, s.scale(6), colHover, colHover)
	}
	ink := chipColor(c.Tone)
	if hot && c.Tone == tray.ChipAsk {
		ink = colWarnHot
	}
	if c.Icon == tray.IconReset {
		x += s.out(hdc, s.icon, x, y+(lineH-s.icon.height)/2, resetGlyph, ink) + s.scale(3)
	}
	s.out(hdc, s.text, x, top, chipText(c), ink)
	if c.Action != tray.ActNone || c.Tip != "" {
		s.cells = append(s.cells, cellBox{r: box, act: c.Action, tip: c.Tip})
	}
}

// paintTip draws the note of the cell under the mouse once it shows (tipOn),
// in the navigation bar's black with the buttons' green edge, under the
// cell, or over it where the sheet has no room below, kept inside the
// sheet (w by h).
func (s *sheet) paintTip(hdc uintptr, w, h int32) {
	if !s.tipOn || s.tip.tip == "" {
		return
	}
	// The cell as just drawn: gone (the rows changed), no note.
	found := false
	for _, c := range s.cells {
		if c.tip == s.tip.tip && c.act == s.tip.act {
			s.tip.r, found = c.r, true
			break
		}
	}
	if !found {
		s.tipOn = false
		return
	}
	pad, edge := s.scale(9), s.scale(8)
	lines := s.wrap(hdc, s.small, s.tip.tip, min(w-2*edge, s.scale(430))-2*pad)
	lh := s.small.height + s.scale(3)
	bw := int32(0)
	for _, ln := range lines {
		bw = max(bw, s.span(hdc, s.small, ln))
	}
	bw += 2 * pad
	bh := int32(len(lines))*lh - s.scale(3) + 2*pad
	r := s.tip.r
	x := max(edge, min(r.Right-bw, w-edge-bw))
	y := r.Bottom + s.scale(4)
	if y+bh > h-edge {
		y = max(edge, r.Top-s.scale(4)-bh)
	}
	s.round(hdc, rect{x, y, x + bw, y + bh}, s.scale(6), colPillLine, colBand)
	for i, ln := range lines {
		s.out(hdc, s.small, x+pad, y+pad+int32(i)*lh, ln, colInk)
	}
}

// wrap is str in lines no wider than w in f, broken between words.
func (s *sheet) wrap(hdc uintptr, f face, str string, w int32) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(str) {
		next := word
		if line != "" {
			next = line + " " + word
		}
		if line != "" && s.span(hdc, f, next) > w {
			lines = append(lines, line)
			next = word
		}
		line = next
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// tag draws a payer's code as a tag at x on a row of the text face and
// returns the room it takes, the space after it included.
func (s *sheet) tag(hdc uintptr, x, top int32, c tray.Chip) int32 {
	border, ink := colPillLine, colPill
	if c.Tone == tray.ChipTagOff {
		border, ink = colRule, colOff
	}
	pad := s.scale(5)
	w := s.span(hdc, s.small, c.Text)
	mid := top + (s.text.height-s.small.height)/2
	s.round(hdc, rect{x, mid - s.scale(2), x + w + 2*pad, mid + s.small.height + s.scale(2)}, s.scale(4), border, colBg)
	s.out(hdc, s.small, x+pad, mid, c.Text, ink)
	return w + 2*pad + s.scale(9)
}

// chipColor is a figure's ink.
func chipColor(t tray.ChipTone) uintptr {
	switch t {
	case tray.ChipDim:
		return colMuted
	case tray.ChipGood:
		return colAccent
	case tray.ChipWarn:
		return colWarn
	case tray.ChipBad:
		return colError
	case tray.ChipPurple:
		return colPurple
	case tray.ChipAsk:
		return colWarn
	}
	return colInk
}

// minWidth is the narrowest client area the sheet is drawn in
// (tray.StyledMinCols characters); measured.
func (s *sheet) minWidth() int32 {
	return 2*s.scale(20) + int32(math.Ceil(s.m.CharW*tray.StyledMinCols))
}
