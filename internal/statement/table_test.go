package statement

import (
	"reflect"
	"testing"

	pdf "github.com/ledongthuc/pdf"
)

// glyphs lays out one line of text: each item is placed at x, one glyph per
// character, 5pt wide, like the PDF library reports them.
func glyphs(y float64, items ...any) []pdf.Text {
	var out []pdf.Text
	for i := 0; i < len(items); i += 2 {
		x := items[i].(float64)
		for _, r := range items[i+1].(string) {
			out = append(out, pdf.Text{S: string(r), X: x, Y: y, W: 5, FontSize: 9})
			x += 5
		}
	}
	return out
}

// right places s so that it ends at x (right-aligned amounts).
func right(x float64, s string) (float64, string) { return x - 5*float64(len(s)), s }

func page(lines ...[]pdf.Text) []line {
	var all []pdf.Text
	for _, l := range lines {
		all = append(all, l...)
	}
	return pageLines(all)
}

func row(y float64, date, details, ref string, debit, credit, balance string) []pdf.Text {
	items := []any{40.0, date, 110.0, details, 300.0, ref}
	for _, v := range []struct {
		x float64
		s string
	}{{450, debit}, {520, credit}, {600, balance}} {
		if v.s != "" {
			x, s := right(v.x, v.s)
			items = append(items, x, s)
		}
	}
	return glyphs(y, items...)
}

func TestBuildTableBankStatement(t *testing.T) {
	p1 := page(
		glyphs(800, 40.0, "KCB BANK KENYA"),
		glyphs(785, 40.0, "Account Number: 1234567890"),
		// Two-line header: "Value" sits over "Date".
		glyphs(760, 40.0, "Value"),
		glyphs(750, 40.0, "Date", 110.0, "Transaction Details", 300.0, "Ref", 420.0, "Money Out", 490.0, "Money In", 570.0, "Balance"),
		row(730, "", "Balance B/F", "", "", "", "1,000.00"),
		row(715, "01/03/2026", "MPESA PAYMENT TO JOHN", "FT123", "200.00", "", "800.00"),
		glyphs(705, 110.0, "DOE 0712345678"),
		row(690, "02 Mar 2026", "SALARY", "FT124", "", "5,000.00", "5,800.00"),
		glyphs(650, 40.0, "Page 1 of 2"),
	)
	p2 := page(
		glyphs(750, 40.0, "Value Date", 110.0, "Transaction Details", 300.0, "Ref", 420.0, "Money Out", 490.0, "Money In", 570.0, "Balance"),
		row(730, "03/03/2026", "TRANSFER FEE", "FT125", "30.00", "", "5,770.00"),
		glyphs(700, 110.0, "Total", 380.0, "230.00", 460.0, "5,000.00"),
	)

	table := buildTable([][]line{p1, p2})
	if table == nil {
		t.Fatal("no table found")
	}
	wantHeaders := []string{"Value Date", "Transaction Details", "Ref", "Money Out", "Money In", "Balance"}
	if !reflect.DeepEqual(table.Headers, wantHeaders) {
		t.Fatalf("headers = %q, want %q", table.Headers, wantHeaders)
	}
	want := [][]string{
		{"", "Balance B/F", "", "", "", "1,000.00"},
		{"01/03/2026", "MPESA PAYMENT TO JOHN DOE 0712345678", "FT123", "200.00", "", "800.00"},
		{"02 Mar 2026", "SALARY", "FT124", "", "5,000.00", "5,800.00"},
		{"03/03/2026", "TRANSFER FEE", "FT125", "30.00", "", "5,770.00"},
		{"", "Total", "", "230.00", "5,000.00", ""},
	}
	if !reflect.DeepEqual(table.Rows, want) {
		t.Fatalf("rows =\n%q\nwant\n%q", table.Rows, want)
	}
	if len(table.Preamble) != 2 || table.Preamble[1] != "Account Number: 1234567890" {
		t.Fatalf("preamble = %q", table.Preamble)
	}
}

func TestBuildTableNoHeader(t *testing.T) {
	p := page(glyphs(800, 40.0, "Just a letter"), glyphs(780, 40.0, "01/03/2026", 200.0, "100.00"))
	if table := buildTable([][]line{p}); table != nil {
		t.Fatalf("expected no table, got %+v", table)
	}
}

func TestHeaderIgnoresDataRows(t *testing.T) {
	l := page(glyphs(700, 40.0, "01/03/2026", 110.0, "Balance enquiry date", 450.0, "30.00"))[0]
	if headerColumns(l) != nil {
		t.Fatal("a data row was taken for a header")
	}
}
