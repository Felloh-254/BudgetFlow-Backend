package mpesa

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	pdf "github.com/ledongthuc/pdf"

	"budgetapp/internal/pdfopen"
)

var (
	ErrInvalidPDFPassword = errors.New("invalid PDF password")
	ErrInvalidStatement   = errors.New("invalid M-Pesa statement")

	statementReceiptRE = regexp.MustCompile(`(?i)\b([a-z0-9]{10})\b`)
	statementDateRE    = regexp.MustCompile(`\b(\d{4}-\d{2}-\d{2}|\d{1,2}[/-]\d{1,2}[/-]\d{2,4})(?:\s*|T)(\d{1,2}:\d{2}(?::\d{2})?\s*(?:AM|PM)?)`)
	statementReverseRE = regexp.MustCompile(`(?i)(?:\breversal(?:\s+of)?(?:\s+(?:transaction|code))*\s+([A-Z0-9]{10})\b|\btransaction\s+([A-Z0-9]{10})\s+has\s+been\s+reversed\b)`)
	// Safaricom's footer, printed on every page below the last row.
	statementFooterRE = regexp.MustCompile(`(?i)\s*(?:to verify the validity|dial \*334#|disclaimer:|page \d+ of \d+)`)
	statementChargeRE = regexp.MustCompile(`(?i)\bcharges?$`)
	// "Fuliza M-Pesa" / "Fuliza MPesa" marks a payment Fuliza helped fund.
	statementFulizaFundedRE  = regexp.MustCompile(`(?i)\bfuliza\s*m-?pesa\b`)
	statementPartyStartRE    = regexp.MustCompile(`(?i)\b(?:to|from|agent till)\b\s*-?\s*`)
	statementPartyFromRE     = regexp.MustCompile(`(?i)\b(?:from|agent till)\b\s*-?\s*`)
	statementAppToCustomerRE = regexp.MustCompile(`(?i)\s*-?\s*\bapp to customer\b.*$`)
	statementBankPrefixRE    = regexp.MustCompile(`(?i)^bank\s+\d+\s*-\s*`)
	statementBankCreditRE    = regexp.MustCompile(`(?i)^\s*(?:business payment from\s+\d+\s*-|bank\s+\d+\s*-.*\bapp\s+to\s+customer\b)`)
	statementRepayRE         = regexp.MustCompile(`(?i)\brepay(?:ment)?\b`)
	statementViaAPIRE        = regexp.MustCompile(`(?i)\s*\bvia\s+api\b.*$`)
	statementBoughtForRE     = regexp.MustCompile(`(?i)\s+by\s*-.*$`)
	// "Unit Trust Withdraw From 4145555 - ZIIDI MMF by MPESA\UnitTrust"
	statementByMpesaRE       = regexp.MustCompile(`(?i)\s+by\s+m-?pesa\b.*$`)
	statementSmallBizRE      = regexp.MustCompile(`(?i)^(?:small|micro\s+sme)\s+business\b`)
	statementAccRE           = regexp.MustCompile(`(?i)\s*\bacc(?:ount)?\b\.?\s*(?:no\.?\s*)?(.*)$`)
	statementLeadingNumberRE = regexp.MustCompile(`^(?:\+?\d[\d*]{3,})`)
)

const (
	// A year of a busy account runs to a few hundred pages.
	maxStatementPages = 600
	maxStatementRows  = 20000
)

type StatementImport struct {
	Messages    []Message
	SkippedRows int
}

type statementColumns struct {
	receipt, completion, details, status, paidIn, withdrawn, balance float64
}

type statementCell int

const (
	receiptCell statementCell = iota
	completionCell
	detailsCell
	statusCell
	paidInCell
	withdrawnCell
	balanceCell
)

func ParseStatement(data []byte, password string) (imported *StatementImport, err error) {
	reader, err := pdfopen.Open(data, password)
	if err != nil {
		if errors.Is(err, pdfopen.ErrInvalidPassword) {
			return nil, ErrInvalidPDFPassword
		}
		return nil, fmt.Errorf("%w: cannot read PDF", ErrInvalidStatement)
	}
	if reader.NumPage() < 1 || reader.NumPage() > maxStatementPages {
		return nil, fmt.Errorf("%w: unsupported page count", ErrInvalidStatement)
	}

	var columns *statementColumns
	var pending *statementRecord
	var records []statementRecord

	flush := func() {
		if pending != nil {
			records = append(records, *pending)
			pending = nil
		}
	}

	for pageNumber := 1; pageNumber <= reader.NumPage(); pageNumber++ {
		texts, err := statementPageText(reader, pageNumber)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot extract PDF text", ErrInvalidStatement)
		}
		if len(texts) == 0 {
			continue
		}
		rows := statementPageRows(texts)
		for _, row := range rows {
			if detected := detectStatementColumns(row.Content); detected != nil {
				flush()
				columns = detected
				continue
			}
			if columns == nil {
				continue
			}
			cells := statementCells(row.Content, *columns)
			code := statementReceiptRE.FindStringSubmatch(cells[receiptCell])
			if code != nil && strings.TrimSpace(cells[completionCell]) != "" {
				flush()
				pending = &statementRecord{
					code:       strings.ToUpper(code[1]),
					completion: cells[completionCell],
					details:    cells[detailsCell],
					status:     cells[statusCell],
					paidIn:     cells[paidInCell],
					withdrawn:  cells[withdrawnCell],
					balance:    cells[balanceCell],
				}
				continue
			}
			if pending != nil && !pending.closed && statementFooterRE.MatchString(statementRowText(row.Content)) {
				// The page footer sits below the last row; never part of it.
				pending.closed = true
				continue
			}
			if pending != nil && !pending.closed {
				// Wrapped cells continue on the next line(s) with no receipt.
				if extra := strings.TrimSpace(cells[detailsCell]); extra != "" {
					pending.details += " " + extra
				}
				if extra := strings.TrimSpace(cells[completionCell]); extra != "" {
					pending.completion += " " + extra
				}
			}
		}
	}
	if columns == nil {
		return nil, fmt.Errorf("%w: statement columns were not found", ErrInvalidStatement)
	}
	flush()
	return statementFromRecords(records)
}

// ParseStatementCSV reads Safaricom's CSV (or Excel saved as CSV) export. It
// has the PDF's columns, so its rows go through the same interpretation.
func ParseStatementCSV(data []byte) (*StatementImport, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	firstLine, _, _ := bytes.Cut(data, []byte("\n"))
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	if bytes.Count(firstLine, []byte(";")) > bytes.Count(firstLine, []byte(",")) {
		reader.Comma = ';'
	}
	var columns map[string]int
	var records []statementRecord
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: the CSV file is damaged", ErrInvalidStatement)
		}
		if c := statementCSVColumns(row); c != nil {
			columns = c
			continue
		}
		if columns == nil {
			continue // title and customer details above the table
		}
		cell := func(name string) string {
			if i, ok := columns[name]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		code := statementReceiptRE.FindString(cell("receipt"))
		if code == "" {
			continue
		}
		record := statementRecord{
			code: strings.ToUpper(code), completion: cell("completion"), details: cell("details"), status: cell("status"),
			paidIn: cell("paid"), withdrawn: cell("withdraw"), balance: cell("balance"),
		}
		if _, ok := columns["status"]; !ok {
			record.status = "Completed" // exports without the column list completed rows only
		}
		records = append(records, record)
		if len(records) > maxStatementRows {
			return nil, fmt.Errorf("%w: too many transaction rows", ErrInvalidStatement)
		}
	}
	if columns == nil {
		return nil, fmt.Errorf("%w: statement columns were not found", ErrInvalidStatement)
	}
	return statementFromRecords(records)
}

// statementCSVColumns maps column names to positions, or returns nil when
// the row is not the table's header.
func statementCSVColumns(row []string) map[string]int {
	columns := map[string]int{}
	for i, cell := range row {
		v := strings.ToLower(strings.TrimSpace(cell))
		for _, name := range []string{"receipt", "completion", "detail", "status", "paid", "withdraw", "balance"} {
			if strings.Contains(v, name) {
				if name == "detail" {
					name = "details"
				}
				if _, taken := columns[name]; !taken {
					columns[name] = i
				}
				break
			}
		}
	}
	for _, required := range []string{"receipt", "completion", "details", "paid", "withdraw"} {
		if _, ok := columns[required]; !ok {
			return nil
		}
	}
	return columns
}

// statementFromRecords interprets the raw rows of a statement.
func statementFromRecords(records []statementRecord) (*StatementImport, error) {
	if len(records) > maxStatementRows {
		return nil, fmt.Errorf("%w: too many transaction rows", ErrInvalidStatement)
	}
	imported := &StatementImport{}
	var charges []bool // parallel to imported.Messages
	var inflows []bool // parallel to imported.Messages: money came in
	for _, record := range records {
		message, skip, err := record.message()
		if err != nil || skip {
			// One unreadable row must not reject a whole year's statement;
			// it is counted so the user is told.
			imported.SkippedRows++
			continue
		}
		imported.Messages = append(imported.Messages, *message)
		charges = append(charges, record.isCharge())
		paidIn, _ := parseStatementAmount(record.paidIn)
		inflows = append(inflows, paidIn > 0)
	}
	imported.Messages, charges, imported.SkippedRows = resolveStatementReversals(imported.Messages, charges, inflows, imported.SkippedRows)
	imported.Messages = foldStatementCharges(imported.Messages, charges)
	// Statements are printed newest first. Return them oldest first so that
	// rows sharing a second keep their real order when sorted by time.
	if n := len(imported.Messages); n > 1 && imported.Messages[0].OccurredAt.After(imported.Messages[n-1].OccurredAt) {
		slices.Reverse(imported.Messages)
	}
	if len(imported.Messages) == 0 {
		return nil, fmt.Errorf("%w: no completed transactions were found", ErrInvalidStatement)
	}
	return imported, nil
}

func statementPageText(reader *pdf.Reader, pageNumber int) (texts []pdf.Text, err error) {
	defer func() {
		if recover() != nil {
			texts = nil
			err = errors.New("malformed PDF page")
		}
	}()
	page := reader.Page(pageNumber)
	if page.V.IsNull() {
		return nil, nil
	}
	return page.Content().Text, nil
}

type statementTextRow struct {
	Content []pdf.Text
}

func statementPageRows(texts []pdf.Text) []statementTextRow {
	byY := make(map[int][]pdf.Text)
	for _, text := range texts {
		if text.S != "" {
			byY[int(math.Round(text.Y))] = append(byY[int(math.Round(text.Y))], text)
		}
	}
	yPositions := make([]int, 0, len(byY))
	for y := range byY {
		yPositions = append(yPositions, y)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(yPositions)))

	rows := make([]statementTextRow, 0, len(yPositions))
	for _, y := range yPositions {
		glyphs := byY[y]
		sort.SliceStable(glyphs, func(i, j int) bool { return glyphs[i].X < glyphs[j].X })
		var row statementTextRow
		for _, glyph := range glyphs {
			if len(row.Content) == 0 {
				row.Content = append(row.Content, glyph)
				continue
			}
			last := &row.Content[len(row.Content)-1]
			gap := glyph.X - (last.X + last.W)
			threshold := math.Max(12, math.Max(glyph.FontSize, last.FontSize)*1.5)
			if glyph.X == last.X || gap <= threshold {
				last.S += glyph.S
				last.W = glyph.X + glyph.W - last.X
				continue
			}
			row.Content = append(row.Content, glyph)
		}
		rows = append(rows, row)
	}
	return rows
}

func detectStatementColumns(texts []pdf.Text) *statementColumns {
	found := map[string]float64{}
	var joined strings.Builder
	for _, text := range texts {
		value := strings.ToLower(strings.TrimSpace(text.S))
		if value == "" {
			continue
		}
		joined.WriteByte(' ')
		joined.WriteString(value)
		switch {
		case strings.Contains(value, "receipt"):
			found["receipt"] = text.X
		case strings.Contains(value, "completion"):
			found["completion"] = text.X
		case value == "time":
			if _, ok := found["completion"]; !ok {
				found["completion"] = text.X
			}
		case strings.Contains(value, "detail"):
			found["details"] = text.X
		case strings.Contains(value, "status"):
			found["status"] = text.X
		case strings.Contains(value, "paid"):
			found["paidIn"] = text.X
		case strings.Contains(value, "withdraw"):
			found["withdrawn"] = text.X
		case strings.Contains(value, "balance"):
			found["balance"] = text.X
		}
	}
	header := joined.String()
	if !strings.Contains(header, "receipt") ||
		!strings.Contains(header, "completion") ||
		!strings.Contains(header, "detail") ||
		!strings.Contains(header, "status") ||
		!strings.Contains(header, "paid") ||
		!strings.Contains(header, "withdraw") ||
		!strings.Contains(header, "balance") {
		return nil
	}
	for _, name := range []string{"receipt", "completion", "details", "status", "paidIn", "withdrawn", "balance"} {
		if _, ok := found[name]; !ok {
			return nil
		}
	}
	positions := []float64{
		found["receipt"], found["completion"], found["details"], found["status"],
		found["paidIn"], found["withdrawn"], found["balance"],
	}
	for i := 1; i < len(positions); i++ {
		if positions[i] <= positions[i-1] {
			return nil
		}
	}
	return &statementColumns{
		receipt:    found["receipt"],
		completion: found["completion"],
		details:    found["details"],
		status:     found["status"],
		paidIn:     found["paidIn"],
		withdrawn:  found["withdrawn"],
		balance:    found["balance"],
	}
}

func statementCells(texts []pdf.Text, columns statementColumns) [7]string {
	starts := []float64{
		columns.receipt,
		columns.completion,
		columns.details,
		columns.status,
		columns.paidIn,
		columns.withdrawn,
		columns.balance,
	}
	var cells [7][]string
	for _, text := range texts {
		cell := 0
		for i := 1; i < len(starts); i++ {
			if text.X >= (starts[i-1]+starts[i])/2 {
				cell = i
			}
		}
		if value := strings.TrimSpace(text.S); value != "" {
			cells[cell] = append(cells[cell], value)
		}
	}
	var result [7]string
	for i := range cells {
		result[i] = strings.Join(cells[i], " ")
	}
	return result
}

type statementRecord struct {
	code, completion, details, status, paidIn, withdrawn, balance string
	closed                                                        bool // a footer followed; later lines are not part of this row
}

// isCharge reports a fee row ("Customer Transfer of Funds Charge", "Pay Bill
// Charge", "Withdrawal Charge", ...). Statements list the fee as its own row
// sharing the receipt number of the payment it belongs to.
func (r statementRecord) isCharge() bool {
	return strings.TrimSpace(r.withdrawn) != "" && statementChargeRE.MatchString(cleanStatementDetails(r.details))
}

func statementRowText(texts []pdf.Text) string {
	parts := make([]string, 0, len(texts))
	for _, t := range texts {
		parts = append(parts, strings.TrimSpace(t.S))
	}
	return strings.Join(parts, " ")
}

// foldStatementCharges adds each fee row to the payment with the same
// receipt number, as the SMS for that payment would report it. A fee with no
// matching payment stays as its own KindCharge row.
func foldStatementCharges(messages []Message, charges []bool) []Message {
	main := map[string]int{}
	for i := range messages {
		m := &messages[i]
		if !charges[i] && isStatementOutflow(m.Kind) {
			if _, ok := main[m.Code]; !ok {
				main[m.Code] = i
			}
		}
	}
	fees := map[int]float64{}
	after := map[int]float64{} // balance once the fee is taken too
	skip := make([]bool, len(messages))
	for i := range messages {
		if !charges[i] {
			continue
		}
		if j, ok := main[messages[i].Code]; ok {
			fees[j] += messages[i].Amount
			if b := messages[i].Balance; b != nil {
				if v, seen := after[j]; !seen || *b < v {
					after[j] = *b
				}
			}
			skip[i] = true
		}
	}
	out := make([]Message, 0, len(messages))
	for i := range messages {
		if skip[i] {
			continue
		}
		m := messages[i]
		if fee, ok := fees[i]; ok {
			m.Fee = math.Round((m.Fee+fee)*100) / 100
			// As in the SMS, the balance is the one after payment and fee.
			if v, ok := after[i]; ok && (m.Balance == nil || v < *m.Balance) {
				m.Balance = &v
			}
		}
		out = append(out, m)
	}
	return out
}

// resolveStatementReversals settles reversal rows whose details do not name
// the original receipt (Safaricom words these several ways). A row sharing
// its receipt with another row reverses that row; otherwise the original is
// not on this statement, so the row is kept as the plain money movement it
// is, which keeps the running balance in step with the statement. Rows with
// neither a reference nor an amount carry nothing and are skipped.
func resolveStatementReversals(messages []Message, charges, inflows []bool, skipped int) ([]Message, []bool, int) {
	originals := map[string]bool{}
	for i := range messages {
		if messages[i].Kind != KindReversal {
			originals[messages[i].Code] = true
		}
	}
	outMessages := messages[:0]
	outCharges := charges[:0]
	for i := range messages {
		m := messages[i]
		if m.Kind == KindReversal {
			details := m.Counterparty
			m.Counterparty = ""
			switch {
			case m.ReversedCode != "":
			case originals[m.Code]:
				m.ReversedCode = m.Code
			case m.Amount <= 0:
				skipped++
				continue
			case inflows[i]:
				m.Kind, m.Counterparty = KindReceived, reversalParty(details)
			default:
				m.Kind, m.Counterparty = KindSent, reversalParty(details)
			}
		}
		outMessages = append(outMessages, m)
		outCharges = append(outCharges, charges[i])
	}
	return outMessages, outCharges, skipped
}

func reversalParty(details string) string {
	if details == "" {
		return "M-Pesa reversal"
	}
	if len(details) > 60 {
		details = details[:60]
	}
	return details
}

func isStatementOutflow(k Kind) bool {
	switch k {
	case KindSent, KindPochi, KindPaybill, KindTill, KindWithdrawal, KindAirtime, KindToMshwari, KindFulizaRepayment:
		return true
	}
	return false
}

func (r statementRecord) message() (*Message, bool, error) {
	status := strings.ToLower(strings.TrimSpace(r.status))
	isReversal := strings.Contains(strings.ToLower(r.details), "reversal") ||
		strings.Contains(strings.ToLower(r.details), "reversed")
	if status != "completed" && status != "complete" && status != "successful" &&
		status != "success" && !(status == "reversed" && isReversal) {
		return nil, true, nil
	}
	dateMatch := statementDateRE.FindStringSubmatch(strings.TrimSpace(r.completion))
	if dateMatch == nil {
		return nil, false, fmt.Errorf("%w: transaction has an invalid completion time", ErrInvalidStatement)
	}
	occurredAt, err := parseStatementDate(dateMatch[1], dateMatch[2])
	if err != nil {
		return nil, false, fmt.Errorf("%w: transaction has an invalid completion time", ErrInvalidStatement)
	}
	paidIn, err := parseStatementAmount(r.paidIn)
	if err != nil {
		return nil, false, fmt.Errorf("%w: transaction has an invalid paid-in amount", ErrInvalidStatement)
	}
	withdrawn, err := parseStatementAmount(r.withdrawn)
	if err != nil {
		return nil, false, fmt.Errorf("%w: transaction has an invalid withdrawn amount", ErrInvalidStatement)
	}
	balance, err := parseStatementAmount(r.balance)
	if err != nil {
		return nil, false, fmt.Errorf("%w: transaction has an invalid balance", ErrInvalidStatement)
	}
	if paidIn > 0 && withdrawn > 0 {
		return nil, false, fmt.Errorf("%w: transaction has both paid-in and withdrawn amounts", ErrInvalidStatement)
	}
	amount := paidIn
	if withdrawn > 0 {
		amount = withdrawn
	}
	details := cleanStatementDetails(r.details)
	kind := statementKind(details, paidIn > 0)
	if r.isCharge() {
		kind = KindCharge
	}
	if amount <= 0 && kind != KindReversal {
		return nil, false, fmt.Errorf("%w: completed transaction has no amount", ErrInvalidStatement)
	}

	message := &Message{
		Code:         r.code,
		Amount:       amount,
		OccurredAt:   occurredAt,
		Kind:         kind,
		BankTransfer: kind == KindReceived && statementBankCreditRE.MatchString(details),
	}
	if strings.TrimSpace(r.balance) != "" && balance >= 0 {
		message.Balance = &balance
	}
	if message.Kind == KindReversal {
		if reversed := statementReverseRE.FindStringSubmatch(details); reversed != nil {
			message.ReversedCode = strings.ToUpper(reversed[1])
			if message.ReversedCode == "" {
				message.ReversedCode = strings.ToUpper(reversed[2])
			}
		}
		// No receipt named: resolveStatementReversals decides what it is.
		message.Counterparty = details
		return message, false, nil
	}
	message.Counterparty, message.AccountRef = statementCounterparty(details, message.Kind)
	return message, false, nil
}

// cleanStatementDetails drops page-footer text that wrapped into a row and
// collapses whitespace.
func cleanStatementDetails(details string) string {
	if loc := statementFooterRE.FindStringIndex(details); loc != nil {
		details = details[:loc[0]]
	}
	return strings.Join(strings.Fields(details), " ")
}

func statementKind(details string, paidIn bool) Kind {
	text := strings.ToLower(details)
	switch {
	case strings.Contains(text, "reversal") || strings.Contains(text, "reversed"):
		return KindReversal
	// Fuliza lending money to cover a payment: the payment itself is a
	// separate row with the same receipt number.
	case strings.Contains(text, "overdraft of credit party"):
		return KindFulizaDraw
	case (strings.Contains(text, "fuliza") || strings.Contains(text, "overdraw") || strings.Contains(text, "od loan")) &&
		statementRepayRE.MatchString(text):
		return KindFulizaRepayment
	}
	// "Pay Bill Fuliza M-Pesa to ...", "Customer Transfer Fuliza MPesa to ...":
	// a normal payment that Fuliza helped fund.
	text = statementFulizaFundedRE.ReplaceAllString(text, " ")
	switch {
	case strings.Contains(text, "m-shwari") && (strings.Contains(text, "withdraw") || strings.Contains(text, "from")):
		return KindFromMshwari
	case strings.Contains(text, "m-shwari") && (strings.Contains(text, "to") || strings.Contains(text, "deposit")):
		return KindToMshwari
	case paidIn && !strings.Contains(text, "deposit"):
		// Money in: "Unit Trust Withdraw From ... ZIIDI MMF" is a withdrawal
		// from savings into M-Pesa, not cash out at an agent.
		return KindReceived
	case strings.Contains(text, "pochi") || strings.Contains(text, "small business") || strings.Contains(text, "micro sme business"):
		return KindPochi
	case strings.Contains(text, "airtime") || strings.Contains(text, "bundle"):
		return KindAirtime
	case strings.Contains(text, "withdraw"):
		return KindWithdrawal
	case strings.Contains(text, "deposit") && paidIn:
		return KindDeposit
	case strings.Contains(text, "pay bill") || strings.Contains(text, "paybill"):
		return KindPaybill
	case strings.Contains(text, "buy goods") || strings.Contains(text, "merchant payment") || strings.Contains(text, "till"):
		return KindTill
	default:
		return KindSent
	}
}

// statementCounterparty pulls the other party's name (and a Paybill account
// number) out of a statement's Details text, e.g.
//
//	"Customer Transfer to 0712***678 - JOHN DOE"            -> "JOHN DOE"
//	"Pay Bill Online to 888880 - KPLC PREPAID Acc. 1234"    -> "KPLC PREPAID", "1234"
//	"Business Payment from 300600 - Equity Bulk Account via API. Original conversation ID is X"
//	                                                        -> "Equity Bulk Account"
//	"Customer Payment to Small Business to - 2547***713 Naom Kebwaro" -> "Naom Kebwaro"
//	"Buy Bundles Online to 4093441 - SAFARICOM DATA BUNDLES by - 2547***877 me"
//	                                                        -> "SAFARICOM DATA BUNDLES"
func statementCounterparty(details string, kind Kind) (string, string) {
	details = strings.TrimSpace(statementFulizaFundedRE.ReplaceAllString(details, " "))
	switch kind {
	case KindAirtime:
		if !strings.Contains(strings.ToLower(details), "bundle") {
			return "Airtime", ""
		}
	case KindCharge:
		return "M-Pesa charges", ""
	case KindFulizaDraw, KindFulizaRepayment:
		return "Fuliza", ""
	}

	party := statementAppToCustomerRE.ReplaceAllString(details, "")
	start := statementPartyStartRE
	if kind == KindReceived || kind == KindDeposit {
		start = statementPartyFromRE // "... APP to Customer" must not win
	}
	if loc := start.FindStringIndex(party); loc != nil {
		party = party[loc[1]:]
		// "Small Business to - 2547***713 NAME", "Micro SME Business with
		// to - 2547***713 NAME": skip the second "to".
		if statementSmallBizRE.MatchString(party) {
			if loc := statementPartyStartRE.FindStringIndex(party); loc != nil {
				party = party[loc[1]:]
			}
		}
	}
	party = statementViaAPIRE.ReplaceAllString(party, "")
	party = statementBoughtForRE.ReplaceAllString(party, "")
	party = statementByMpesaRE.ReplaceAllString(party, "")

	account := ""
	if kind == KindPaybill {
		if m := statementAccRE.FindStringSubmatchIndex(party); m != nil {
			account = strings.Trim(party[m[2]:m[3]], " .,:;-")
			party = party[:m[0]]
		}
	}
	party = statementBankPrefixRE.ReplaceAllString(strings.TrimSpace(party), "")
	return cleanStatementParty(party), account
}

// cleanStatementParty strips leading business/phone numbers and separators.
func cleanStatementParty(value string) string {
	value = strings.TrimSpace(value)
	for {
		next := statementLeadingNumberRE.ReplaceAllString(value, "")
		next = strings.TrimLeft(next, " .,:;-")
		if next == value {
			break
		}
		value = next
	}
	value = strings.Join(strings.Fields(value), " ")
	return strings.Trim(value, " .,:;-")
}

func parseStatementAmount(value string) (float64, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "-" || value == "—" {
		return 0, nil
	}
	value = strings.ToUpper(value)
	value = strings.NewReplacer(",", "", " ", "", "KES", "", "KSH.", "", "KSH", "").Replace(value)
	negative := strings.HasPrefix(value, "(") && strings.HasSuffix(value, ")")
	value = strings.Trim(value, "()")
	amount, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, errors.New("invalid amount")
	}
	if negative {
		amount = -amount
	}
	return math.Abs(amount), nil
}

func parseStatementDate(date, clock string) (time.Time, error) {
	clock = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(clock), " ", ""))
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2/1/2006 15:04:05",
		"2/1/2006 15:04",
		"2-1-2006 15:04:05",
		"2-1-2006 15:04",
		"2/1/06 15:04:05",
		"2/1/06 15:04",
		"2-1-06 15:04:05",
		"2-1-06 15:04",
		"2/1/2006 3:04:05PM",
		"2/1/2006 3:04PM",
		"2-1-2006 3:04:05PM",
		"2-1-2006 3:04PM",
		"2/1/06 3:04:05PM",
		"2/1/06 3:04PM",
		"2-1-06 3:04:05PM",
		"2-1-06 3:04PM",
	} {
		if occurredAt, err := time.ParseInLocation(layout, date+" "+clock, eat); err == nil {
			return occurredAt, nil
		}
	}
	return time.Time{}, errors.New("invalid date")
}
