package mpesa

import (
	"errors"
	"math"
	"testing"
	"time"

	pdf "github.com/ledongthuc/pdf"
)

func TestDetectStatementColumnsAndSplitRow(t *testing.T) {
	header := []pdf.Text{
		{X: 10, S: "Receipt No."},
		{X: 100, S: "Completion"},
		{X: 120, S: "Time"},
		{X: 200, S: "Details"},
		{X: 300, S: "Transaction Status"},
		{X: 400, S: "Paid In"},
		{X: 500, S: "Withdrawn"},
		{X: 600, S: "Balance"},
	}
	columns := detectStatementColumns(header)
	if columns == nil {
		t.Fatal("expected statement headers to be detected")
	}
	if columns.completion != 100 {
		t.Fatalf("completion column x = %v, want 100", columns.completion)
	}

	row := []pdf.Text{
		{X: 12, S: "TKABC12345"},
		{X: 102, S: "14/07/2026 10:32:00"},
		{X: 202, S: "Customer Transfer from JOHN KAMAU"},
		{X: 302, S: "Completed"},
		{X: 402, S: "-"},
		{X: 502, S: "-"},
		{X: 602, S: "KES 3,250.50"},
	}
	cells := statementCells(row, *columns)
	if cells[receiptCell] != "TKABC12345" || cells[completionCell] != "14/07/2026 10:32:00" {
		t.Fatalf("receipt/time cells = %q / %q", cells[receiptCell], cells[completionCell])
	}
}

func TestStatementRecordMapsCompletedTransactions(t *testing.T) {
	record := statementRecord{
		code:       "TKABC12345",
		completion: "14/07/2026 10:32:00",
		details:    "Customer Transfer from JOHN KAMAU",
		status:     "Completed",
		paidIn:     "KES 1,500.00",
		balance:    "KES 3,250.50",
	}
	message, skipped, err := record.message()
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if skipped {
		t.Fatal("completed transaction was skipped")
	}
	if message.Code != record.code || message.Kind != KindReceived || message.Amount != 1500 ||
		message.Counterparty != "JOHN KAMAU" || message.Balance == nil || *message.Balance != 3250.5 {
		t.Fatalf("message = %+v", message)
	}

	record = statementRecord{
		code:       "TKDEF12345",
		completion: "14/07/2026 10:40:00",
		details:    "Pay Bill to 123456 - KPLC account 37123456789",
		status:     "Completed",
		withdrawn:  "1,200.00",
	}
	message, skipped, err = record.message()
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if skipped || message.Kind != KindPaybill || message.Amount != 1200 ||
		message.Counterparty != "KPLC" || message.AccountRef != "37123456789" {
		t.Fatalf("paybill message = %+v skipped=%v", message, skipped)
	}
}

func TestStatementRecordSkipsUnsuccessfulAndHandlesReversal(t *testing.T) {
	record := statementRecord{
		code:       "TKABC12345",
		completion: "14/07/2026 10:32:00",
		details:    "Customer Transfer to JOHN KAMAU",
		status:     "Failed",
		withdrawn:  "1,000.00",
	}
	if message, skipped, err := record.message(); err != nil || !skipped || message != nil {
		t.Fatalf("failed transaction = message:%+v skipped:%v err:%v", message, skipped, err)
	}

	record.status = "Completed"
	record.details = "Reversal of transaction TKB2C3D4E5"
	message, skipped, err := record.message()
	if err != nil {
		t.Fatalf("reversal message: %v", err)
	}
	if skipped || message.Kind != KindReversal || message.ReversedCode != "TKB2C3D4E5" {
		t.Fatalf("reversal message = %+v skipped=%v", message, skipped)
	}
}

func TestStatementRecordParsesSafaricomISODates(t *testing.T) {
	for _, completion := range []string{
		"2026-11-29 18:45:12",
		"2026-11-2918:45:12", // glyphs merged without the space
	} {
		msg, skip, err := statementRecord{
			code:       "TKABC12345",
			completion: completion,
			details:    "Customer Transfer to 0712345678 - JOHN DOE",
			status:     "Completed",
			withdrawn:  "-500.00",
			balance:    "1,250.00",
		}.message()
		if err != nil || skip {
			t.Fatalf("%q: err=%v skip=%v", completion, err, skip)
		}
		want := time.Date(2026, 11, 29, 18, 45, 12, 0, eat)
		if !msg.OccurredAt.Equal(want) || msg.Amount != 500 {
			t.Fatalf("%q: got %v amount %v", completion, msg.OccurredAt, msg.Amount)
		}
	}
}

func TestStatementKindAndCounterpartyFromSafaricomDetails(t *testing.T) {
	cases := []struct {
		details, withdrawn, paidIn string
		kind                       Kind
		party, account             string
	}{
		{"Customer Transfer to 0712***678 - JOHN DOE", "100.00", "", KindSent, "JOHN DOE", ""},
		{"Customer Transfer Fuliza MPesa to 0712***678 - JOHN DOE", "100.00", "", KindSent, "JOHN DOE", ""},
		{"Pay Bill Fuliza M-Pesa to 888880 - KPLC PREPAID Acc. 54321", "100.00", "", KindPaybill, "KPLC PREPAID", "54321"},
		{"OverDraft of Credit Party", "", "40.00", KindFulizaDraw, "Fuliza", ""},
		{"OD Loan Repayment to 232323 - M-PESA Overdraw", "40.00", "", KindFulizaRepayment, "Fuliza", ""},
		{"Business Payment from 300600 - Equity Bulk Account via API. Original conversation ID is MBNHE9KCJPRUNWON", "", "3000.00", KindReceived, "Equity Bulk Account", ""},
		{"Funds received from 254119***332 - DIANA OMOLO", "", "500.00", KindReceived, "DIANA OMOLO", ""},
		{"Customer Payment to Small Business to - 254740***713 Naom Kebwaro", "60.00", "", KindPochi, "Naom Kebwaro", ""},
		{"Merchant Payment to 5004321 - Naivas Juja City", "300.00", "", KindTill, "Naivas Juja City", ""},
		{"Buy Bundles Online to 4093441 - SAFARICOM DATA BUNDLES by - 254797***877 felix", "20.00", "", KindAirtime, "SAFARICOM DATA BUNDLES", ""},
		{"Airtime Purchase", "20.00", "", KindAirtime, "Airtime", ""},
		{"Pay Bill Online to 247247 - Equity Paybill Acc. 0797890877", "200.00", "", KindPaybill, "Equity Paybill", "0797890877"},
		{"Customer Withdrawal At Agent Till 12345 - JUJA AGENT", "1000.00", "", KindWithdrawal, "JUJA AGENT", ""},
		{"Customer Transfer of Funds Charge", "7.00", "", KindCharge, "M-Pesa charges", ""},
		{`Unit Trust Invest To 4145555 - ZIIDI MMF by M-PESA\UnitTrust`, "-20,000.00", "", KindSent, "ZIIDI MMF", ""},
		{`Unit Trust Withdraw From 4145555 - ZIIDI MMF by MPESA\UnitTrust`, "", "1,000.00", KindReceived, "ZIIDI MMF", ""},
		{"OD Loan Repayment to 3201003 - Fuliza II Overdraw", "-186.92", "", KindFulizaRepayment, "Fuliza", ""},
		{"Customer Send Money to Micro SME Business with Fuliza MPesa to - 254740***713 Naom Kebwaro", "-60.00", "", KindPochi, "Naom Kebwaro", ""},
		{"Merchant Payment Fuliza M-Pesa to 6692991 - STEPHEN MUCHERU MAINA", "-95.00", "", KindTill, "STEPHEN MUCHERU MAINA", ""},
		{"Customer Bundle Purchase to 244441SAFARICOM POSTPAID BUNDLES by - 254797***877 felix", "-20.00", "", KindAirtime, "SAFARICOM POSTPAID BUNDLES", ""},
		{"Bank 517819 - IM BANK LIMITED- APP to Customer", "", "3300.00", KindReceived, "IM BANK LIMITED", ""},
		{"CYNTHIA KEMUNTO To verify the validity of this M-PESA statement dial *334#, select My account", "30.00", "", KindSent, "CYNTHIA KEMUNTO", ""},
	}
	for _, c := range cases {
		msg, skip, err := statementRecord{
			code: "UC5JR8ETWO", completion: "2026-11-29 18:45:12", details: c.details,
			status: "Completed", withdrawn: c.withdrawn, paidIn: c.paidIn,
		}.message()
		if err != nil || skip {
			t.Fatalf("%q: err=%v skip=%v", c.details, err, skip)
		}
		if msg.Kind != c.kind || msg.Counterparty != c.party || msg.AccountRef != c.account {
			t.Errorf("%q: got kind=%s party=%q acc=%q, want %s %q %q",
				c.details, msg.Kind, msg.Counterparty, msg.AccountRef, c.kind, c.party, c.account)
		}
	}
}

func TestFoldStatementChargesIntoPayment(t *testing.T) {
	msgs := []Message{
		{Code: "AAA", Kind: KindSent, Amount: 176.65},
		{Code: "AAA", Kind: KindFulizaDraw, Amount: 176.65},
		{Code: "AAA", Kind: KindCharge, Amount: 7},
		{Code: "BBB", Kind: KindCharge, Amount: 4}, // no payment to attach to
	}
	out := foldStatementCharges(msgs, []bool{false, false, true, true})
	if len(out) != 3 || out[0].Fee != 7 || out[1].Fee != 0 || out[2].Kind != KindCharge || out[2].Amount != 4 {
		t.Fatalf("folded = %+v", out)
	}
}

func TestParseStatementCSV(t *testing.T) {
	data := "\xef\xbb\xbfM-PESA STATEMENT\nCustomer Name,TEST\n" +
		"Receipt No.,Completion Time,Details,Transaction Status,Paid In,Withdrawn,Balance\n" +
		"UKB2222222,2026-11-29 18:45:12,Customer Transfer of Funds Charge,Completed,,-7.00,\"1,493.00\"\n" +
		"UKB2222222,2026-11-29 18:45:12,Customer Transfer to 0712***678 - JANE DOE,Completed,,-500.00,\"1,500.00\"\n" +
		"UKB3333333,not a date,Customer Transfer to 0712***678 - JANE DOE,Completed,,-5.00,10.00\n" +
		"UKB4444444,2026-11-28 10:00:00,Customer Transfer to 0712***678 - JANE DOE,Failed,,-900.00,\"2,000.00\"\n" +
		"UKB1111111,29/11/2026 09:00:00,Funds received from 0722***111 - JOHN DOE,Completed,\"2,000.00\",,\"2,000.00\"\n"
	got, err := ParseStatementCSV([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.SkippedRows != 2 {
		t.Fatalf("messages=%+v skipped=%d", got.Messages, got.SkippedRows)
	}
	in, out := got.Messages[0], got.Messages[1] // oldest first
	if in.Kind != KindReceived || in.Amount != 2000 || in.Counterparty != "JOHN DOE" {
		t.Errorf("received = %+v", in)
	}
	if out.Kind != KindSent || out.Fee != 7 || *out.Balance != 1493 || out.Counterparty != "JANE DOE" {
		t.Errorf("sent = %+v", out)
	}
	if _, err := ParseStatementCSV([]byte("Title,Amount\nLunch,200\n")); !errors.Is(err, ErrInvalidStatement) {
		t.Errorf("generic CSV: err = %v", err)
	}
}

func TestFoldedChargeKeepsFinalBalance(t *testing.T) {
	out := foldStatementCharges([]Message{
		{Code: "AAA", Kind: KindCharge, Amount: 7, Balance: ptr(93)},
		{Code: "AAA", Kind: KindSent, Amount: 400, Balance: ptr(100)},
	}, []bool{true, false})
	if len(out) != 1 || out[0].Fee != 7 || *out[0].Balance != 93 {
		t.Fatalf("folded = %+v", out)
	}
}

func TestResolveStatementReversalsWithoutNamedReceipt(t *testing.T) {
	messages := []Message{
		{Code: "TKA1B2C3D4", Kind: KindSent, Amount: 500},
		{Code: "TKA1B2C3D4", Kind: KindReversal, Amount: 500, Counterparty: "Reversal"},
		{Code: "TKZ9Y8X7W6", Kind: KindReversal, Amount: 200, Counterparty: "Customer Transfer Reversal"},
		{Code: "TKQ1Q2Q3Q4", Kind: KindReversal, Amount: 50, Counterparty: "Reversal"},
		{Code: "TKE5E6E7E8", Kind: KindReversal, Amount: 0, Counterparty: "Reversal"},
		{Code: "TKN0M9L8K7", Kind: KindReversal, ReversedCode: "TKA1B2C3D4", Counterparty: "Reversal of TKA1B2C3D4"},
	}
	charges := make([]bool, len(messages))
	inflows := []bool{false, true, true, false, false, true}
	got, gotCharges, skipped := resolveStatementReversals(messages, charges, inflows, 0)
	if skipped != 1 || len(got) != 5 || len(gotCharges) != 5 {
		t.Fatalf("skipped=%d len=%d charges=%d", skipped, len(got), len(gotCharges))
	}
	if got[1].Kind != KindReversal || got[1].ReversedCode != "TKA1B2C3D4" || got[1].Counterparty != "" {
		t.Fatalf("same-receipt reversal = %+v", got[1])
	}
	if got[2].Kind != KindReceived || got[2].Counterparty != "Customer Transfer Reversal" {
		t.Fatalf("unmatched inflow reversal = %+v", got[2])
	}
	if got[3].Kind != KindSent {
		t.Fatalf("unmatched outflow reversal = %+v", got[3])
	}
	if got[4].ReversedCode != "TKA1B2C3D4" || got[4].Counterparty != "" {
		t.Fatalf("named reversal = %+v", got[4])
	}
}

// Fuliza covering three payments, then a Ziidi MMF withdrawal paying it off:
// replaying the rows must land on every balance the statement printed.
func TestStatementFulizaCycleMatchesBalances(t *testing.T) {
	rows := []struct{ code, at, details, in, out, bal string }{ // oldest first
		{"UKJJR2TRLR", "2026-11-19 17:08:32", "Customer Payment to Small Business to - 254715***567 JULIA OMBIMA", "", "-50.00", "69.94"},
		{"UKJJR2U8K0", "2026-11-19 18:25:24", "OverDraft of Credit Party", "30.06", "", "100.00"},
		{"UKJJR2U8K0", "2026-11-19 18:25:24", "Merchant Payment Fuliza M-Pesa to 7100484 - NICCO MOVERSKCU 859S", "", "-100.00", "0.00"},
		{"UKJJR2USLI", "2026-11-19 20:11:32", "OverDraft of Credit Party", "95.00", "", "95.00"},
		{"UKJJR2USLI", "2026-11-19 20:11:32", "Merchant Payment Fuliza M-Pesa to 6692991 - STEPHEN MUCHERU MAINA", "", "-95.00", "0.00"},
		{"UKJJR2V0JE", "2026-11-19 20:14:14", "OverDraft of Credit Party", "60.00", "", "60.00"},
		{"UKJJR2V0JE", "2026-11-19 20:14:14", "Customer Send Money to Micro SME Business with Fuliza MPesa to - 254740***713 Naom Kebwaro", "", "-60.00", "0.00"},
		{"UKJJR2VBD4", "2026-11-19 21:09:02", `Unit Trust Withdraw From 4145555 - ZIIDI MMF by MPESA\UnitTrust`, "1,000.00", "", "1,000.00"},
		{"UKJJR2V4X0", "2026-11-19 21:09:02", "OD Loan Repayment to 3201003 - Fuliza II Overdraw", "", "-186.92", "813.08"},
		{"UKKJR2VTT9", "2026-11-20 05:43:57", "Customer Payment to Small Business to - 254711***997 HANNAH MWANGI", "", "-50.00", "763.08"},
		{"UKKJR2W1YR", "2026-11-20 07:39:39", `Unit Trust Withdraw From 4145555 - ZIIDI MMF by MPESA\UnitTrust`, "1,022.00", "", "1,785.08"},
	}
	wallet, fuliza := 119.94, 0.0
	for _, r := range rows {
		m, _, err := statementRecord{code: r.code, completion: r.at, details: r.details, status: "Completed", paidIn: r.in, withdrawn: r.out, balance: r.bal}.message()
		if err != nil {
			t.Fatalf("%s: %v", r.code, err)
		}
		switch m.Kind {
		case KindReceived, KindFulizaDraw:
			wallet += m.Amount
			if m.Kind == KindFulizaDraw {
				fuliza -= m.Amount
			}
		case KindFulizaRepayment:
			wallet -= m.Amount
			fuliza += m.Amount
		default:
			wallet -= m.Amount
		}
		if math.Abs(wallet-*m.Balance) > 0.005 {
			t.Fatalf("%s (%s): wallet %.2f, statement says %.2f", r.code, m.Kind, wallet, *m.Balance)
		}
	}
	// 185.06 drawn, 186.92 repaid: 1.86 of Fuliza fees the statement never lists.
	if math.Abs(fuliza-1.86) > 0.005 {
		t.Fatalf("fuliza overpaid by %.2f, want 1.86", fuliza)
	}
}
