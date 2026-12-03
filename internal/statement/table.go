// Package statement turns a bank statement PDF into a plain table (header
// names plus rows of cell text), the same shape a CSV or Excel export has.
// It knows nothing about any one bank: the client maps the columns.
package statement

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	pdf "github.com/ledongthuc/pdf"

	"budgetapp/internal/pdfopen"
)

var (
	ErrInvalidPassword = errors.New("invalid PDF password")
	ErrNoText          = errors.New("this PDF has no readable text; it may be a scanned image")
	ErrNoTable         = errors.New("no transaction table was found in this PDF")
	ErrUnreadable      = errors.New("cannot read this PDF")
)

const (
	maxPages       = 600
	maxRows        = 20000
	maxPreamble    = 40
	maxCellLength  = 500
	maxHeaderCells = 16
)

// Table is a statement's transaction table.
type Table struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
	// Text above the table on the first page (bank name, account number,
	// statement period), so the client can recognise the bank.
	Preamble []string `json:"preamble"`
	Pages    int      `json:"pages"`
}

// A token is a run of text on one line: a word or a phrase separated by
// single spaces. Cells are built from whole tokens so that a number is
// never split between two columns.
type token struct {
	s        string
	x, right float64
	size     float64
}

type line struct {
	y      float64
	size   float64
	tokens []token
}

type column struct {
	header      string
	left, right float64 // the header's own extent
	lo, hi      float64 // the band of the page that belongs to it
}

type role int

const (
	roleNone role = iota
	roleDate
	roleDetails
	roleRef
	roleDebit
	roleCredit
	roleAmount
	roleBalance
)

// ExtractTable reads the transaction table from a text-based statement PDF.
func ExtractTable(data []byte, password string) (*Table, error) {
	reader, err := pdfopen.Open(data, password)
	if err != nil {
		if errors.Is(err, pdfopen.ErrInvalidPassword) {
			return nil, ErrInvalidPassword
		}
		return nil, ErrUnreadable
	}
	n := reader.NumPage()
	if n < 1 || n > maxPages {
		return nil, fmt.Errorf("%w: unsupported page count", ErrUnreadable)
	}

	pages := make([][]line, 0, n)
	sawText := false
	for i := 1; i <= n; i++ {
		texts, err := pageText(reader, i)
		if err != nil {
			return nil, ErrUnreadable
		}
		if len(texts) > 0 {
			sawText = true
		}
		pages = append(pages, pageLines(texts))
	}
	if !sawText {
		return nil, ErrNoText
	}
	table := buildTable(pages)
	if table == nil {
		return nil, ErrNoTable
	}
	table.Pages = n
	return table, nil
}

func pageText(reader *pdf.Reader, number int) (texts []pdf.Text, err error) {
	defer func() {
		if recover() != nil {
			texts, err = nil, errors.New("malformed PDF page")
		}
	}()
	page := reader.Page(number)
	if page.V.IsNull() {
		return nil, nil
	}
	return page.Content().Text, nil
}

// pageLines groups glyphs into lines (top to bottom) and each line into
// tokens (left to right).
func pageLines(texts []pdf.Text) []line {
	byY := map[int][]pdf.Text{}
	for _, t := range texts {
		if strings.TrimSpace(t.S) == "" && t.S != " " {
			continue
		}
		y := int(math.Round(t.Y))
		byY[y] = append(byY[y], t)
	}
	ys := make([]int, 0, len(byY))
	for y := range byY {
		ys = append(ys, y)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ys)))

	lines := make([]line, 0, len(ys))
	for _, y := range ys {
		glyphs := byY[y]
		sort.SliceStable(glyphs, func(i, j int) bool { return glyphs[i].X < glyphs[j].X })
		var l line
		l.y = float64(y)
		var cur *token
		for _, g := range glyphs {
			size := math.Max(g.FontSize, 1)
			l.size = math.Max(l.size, size)
			if g.S == " " || strings.TrimSpace(g.S) == "" {
				if cur != nil {
					cur.s += " "
				}
				continue
			}
			// Glyphs closer than about half a character belong to the same
			// phrase; table columns are separated by much wider gaps.
			if cur != nil && g.X-cur.right <= math.Max(size, cur.size)*0.6 {
				cur.s += g.S
				cur.right = math.Max(cur.right, g.X+g.W)
				continue
			}
			l.tokens = append(l.tokens, token{s: g.S, x: g.X, right: g.X + g.W, size: size})
			cur = &l.tokens[len(l.tokens)-1]
		}
		for i := range l.tokens {
			l.tokens[i].s = strings.Join(strings.Fields(l.tokens[i].s), " ")
		}
		if len(l.tokens) > 0 {
			lines = append(lines, l)
		}
	}
	return lines
}

func headerRole(s string) role {
	v := strings.ToLower(strings.TrimSpace(s))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(v, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("balance"):
		return roleBalance
	case has("date"):
		return roleDate
	case has("debit", "withdraw", "money out", "paid out", "payments") || v == "dr" || v == "out":
		return roleDebit
	case has("credit", "deposit", "money in", "paid in", "receipts", "lodgement") || v == "cr" || v == "in":
		return roleCredit
	case has("amount"):
		return roleAmount
	case has("ref", "cheque", "receipt", "serial"):
		return roleRef
	case has("detail", "description", "narration", "narrative", "particular", "transaction", "remarks"):
		return roleDetails
	}
	return roleNone
}

// headerColumns reports whether l is a table header and returns its columns.
func headerColumns(l line) []column {
	if len(l.tokens) < 3 || len(l.tokens) > maxHeaderCells {
		return nil
	}
	roles := map[role]bool{}
	for _, t := range l.tokens {
		if dateStartRE.MatchString(t.s) || amountRE.MatchString(t.s) {
			return nil // a data row that happens to mention "balance"
		}
		roles[headerRole(t.s)] = true
	}
	money := roles[roleDebit] || roles[roleCredit] || roles[roleAmount]
	if !roles[roleDate] || !money || !(roles[roleBalance] || roles[roleDetails]) {
		return nil
	}
	cols := make([]column, len(l.tokens))
	for i, t := range l.tokens {
		cols[i] = column{header: t.s, left: t.x, right: t.right}
	}
	for i := range cols {
		cols[i].lo, cols[i].hi = math.Inf(-1), math.Inf(1)
		if i > 0 {
			cols[i].lo = (cols[i-1].right + cols[i].left) / 2
		}
		if i < len(cols)-1 {
			cols[i].hi = (cols[i].right + cols[i+1].left) / 2
		}
	}
	return cols
}

// mergeHeaderAbove folds a header split over two lines ("Value" above
// "Date") into the header line, and reports whether it did.
func mergeHeaderAbove(cols []column, above line, header line) bool {
	if header.y-above.y > 0 || above.y-header.y > 2.2*math.Max(header.size, 6) {
		return false
	}
	for _, t := range above.tokens {
		if dateStartRE.MatchString(t.s) || amountRE.MatchString(t.s) {
			return false
		}
		i := columnFor(cols, t)
		if t.right < cols[i].left-20 || t.x > cols[i].right+20 {
			return false // not sitting over a header cell: not part of the header
		}
	}
	for _, t := range above.tokens {
		i := columnFor(cols, t)
		cols[i].header = t.s + " " + cols[i].header
	}
	return true
}

// columnFor picks the column a token overlaps most, falling back to the
// nearest header for tokens that sit in a gap.
func columnFor(cols []column, t token) int {
	best, bestOverlap := -1, 0.0
	for i, c := range cols {
		o := math.Min(t.right, c.hi) - math.Max(t.x, c.lo)
		if o > bestOverlap {
			best, bestOverlap = i, o
		}
	}
	if best >= 0 {
		return best
	}
	mid := (t.x + t.right) / 2
	best, bestDist := 0, math.Inf(1)
	for i, c := range cols {
		if d := math.Abs(mid - (c.left+c.right)/2); d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

var (
	dateStartRE = regexp.MustCompile(`(?i)^\s*(?:\d{4}-\d{1,2}-\d{1,2}|\d{1,2}[/.\-]\d{1,2}[/.\-]\d{2,4}|\d{1,2}[\s\-/]*(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*[\s\-/,]*\d{2,4})`)
	amountRE    = regexp.MustCompile(`^\(?-?[\d,]+\.\d{2}\)?(?:\s*(?:CR|DR|Cr|Dr))?$`)
)

func buildTable(pages [][]line) *Table {
	var t *Table
	var cols []column
	var dateCol int
	var moneyCols []int
	var pending []string
	var lastY, lastSize float64
	attached := false // the previous line belonged to pending

	flush := func() {
		if pending != nil && len(t.Rows) < maxRows {
			t.Rows = append(t.Rows, pending)
		}
		pending = nil
	}

	for pi, lines := range pages {
		for li, l := range lines {
			if c := headerColumns(l); c != nil {
				preambleEnd := li
				if li > 0 && mergeHeaderAbove(c, lines[li-1], l) {
					preambleEnd = li - 1
				}
				if t == nil {
					t = &Table{}
					for _, col := range c {
						t.Headers = append(t.Headers, col.header)
					}
					if pi == 0 {
						for _, p := range lines[:preambleEnd] {
							if len(t.Preamble) < maxPreamble {
								t.Preamble = append(t.Preamble, lineText(p))
							}
						}
					}
				}
				if t != nil && len(c) == len(t.Headers) {
					flush()
					cols = c
					dateCol, moneyCols = -1, nil
					for i, col := range c {
						switch headerRole(col.header) {
						case roleDate:
							if dateCol < 0 {
								dateCol = i
							}
						case roleDebit, roleCredit, roleAmount, roleBalance:
							moneyCols = append(moneyCols, i)
						}
					}
				}
				attached = false
				continue
			}
			if cols == nil {
				continue
			}
			cells := make([]string, len(cols))
			for _, tok := range l.tokens {
				i := columnFor(cols, tok)
				if cells[i] != "" {
					cells[i] += " "
				}
				cells[i] += tok.s
			}
			for i := range cells {
				if len(cells[i]) > maxCellLength {
					cells[i] = cells[i][:maxCellLength]
				}
			}

			if dateCol >= 0 && dateStartRE.MatchString(cells[dateCol]) {
				flush()
				pending = cells
				lastY, lastSize, attached = l.y, l.size, true
				continue
			}
			hasMoney := false
			for _, i := range moneyCols {
				if strings.TrimSpace(cells[i]) != "" {
					hasMoney = true
				}
			}
			near := attached && lastY-l.y <= 2.2*math.Max(lastSize, 6)
			if pending != nil && near && !hasMoney {
				// A wrapped cell continues on the next line.
				for i, v := range cells {
					if v == "" {
						continue
					}
					if pending[i] != "" {
						pending[i] += " "
					}
					pending[i] += v
				}
				lastY = l.y
				continue
			}
			// Totals, footers and opening-balance lines: keep lines with
			// figures (the client reads "Balance B/F" from them), drop the rest.
			flush()
			attached = false
			if hasMoney && len(t.Rows) < maxRows {
				t.Rows = append(t.Rows, cells)
			}
		}
		flush()
		attached = false
	}
	if t == nil || len(t.Rows) == 0 {
		return nil
	}
	return t
}

func lineText(l line) string {
	parts := make([]string, len(l.tokens))
	for i, t := range l.tokens {
		parts[i] = t.s
	}
	return strings.Join(parts, "  ")
}
