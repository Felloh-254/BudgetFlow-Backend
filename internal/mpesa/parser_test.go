package mpesa

import (
	"errors"
	"testing"
	"time"
)

// All names, numbers and codes below are fictional.
var receivedAt = time.Date(2026, 7, 20, 12, 0, 0, 0, eat)

func ptr(v float64) *float64 { return &v }

func at(day, hour, min int) time.Time {
	return time.Date(2026, 7, day, hour, min, 0, 0, eat)
}

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		body string
		want Message
	}{
		{
			name: "received from person",
			body: "TKA1B2C3D4 Confirmed.You have received Ksh1,500.00 from JOHN KAMAU 0712345678 on 14/7/26 at 10:32 AM  New M-PESA balance is Ksh3,250.50. Earn interest daily on Ziidi MMF,Dial *334#",
			want: Message{Code: "TKA1B2C3D4", Kind: KindReceived, Amount: 1500, Counterparty: "JOHN KAMAU", CounterpartyPhone: "0712345678", OccurredAt: at(14, 10, 32), Balance: ptr(3250.50)},
		},
		{
			name: "received from bank shortcode",
			body: "TKA2B3C4D5 Confirmed.You have received Ksh20,000.00 from KCB BANK 522522 on 15/7/26 at 4:05 PM New M-PESA balance is Ksh23,250.50.",
			want: Message{Code: "TKA2B3C4D5", Kind: KindReceived, Amount: 20000, Counterparty: "KCB BANK", CounterpartyPhone: "522522", OccurredAt: at(15, 16, 5), Balance: ptr(23250.50)},
		},
		{
			name: "received with masked number",
			body: "TKA3B4C5D6 Confirmed.You have received Ksh250.00 from MARY ATIENO 0722***111 on 16/7/26 at 7:00 AM New M-PESA balance is Ksh500.00.",
			want: Message{Code: "TKA3B4C5D6", Kind: KindReceived, Amount: 250, Counterparty: "MARY ATIENO", CounterpartyPhone: "0722***111", OccurredAt: at(16, 7, 0), Balance: ptr(500)},
		},
		{
			name: "sent to person",
			body: "TKB2C3D4E5 Confirmed. Ksh500.00 sent to JANE WANJIKU 0722111222 on 14/7/26 at 1:05 PM. New M-PESA balance is Ksh2,750.50. Transaction cost, Ksh7.00. Amount you can transact within the day is 499,500.00. Earn interest daily on Ziidi MMF,Dial *334#",
			want: Message{Code: "TKB2C3D4E5", Kind: KindSent, Amount: 500, Fee: 7, Counterparty: "JANE WANJIKU", CounterpartyPhone: "0722111222", OccurredAt: at(14, 13, 5), Balance: ptr(2750.50)},
		},
		{
			name: "paybill",
			body: "TKC3D4E5F6 Confirmed. Ksh1,200.00 sent to KPLC PREPAID for account 37123456789 on 14/7/26 at 2:15 PM New M-PESA balance is Ksh1,543.50. Transaction cost, Ksh5.00.Amount you can transact within the day is 498,300.00.",
			want: Message{Code: "TKC3D4E5F6", Kind: KindPaybill, Amount: 1200, Fee: 5, Counterparty: "KPLC PREPAID", AccountRef: "37123456789", OccurredAt: at(14, 14, 15), Balance: ptr(1543.50)},
		},
		{
			name: "paybill rent with text account",
			body: "TKC4D5E6F7 Confirmed. Ksh15,000.00 sent to SUNRISE APARTMENTS LTD for account HOUSE B4 on 1/7/26 at 9:00 AM New M-PESA balance is Ksh2,000.00. Transaction cost, Ksh108.00.",
			want: Message{Code: "TKC4D5E6F7", Kind: KindPaybill, Amount: 15000, Fee: 108, Counterparty: "SUNRISE APARTMENTS LTD", AccountRef: "HOUSE B4", OccurredAt: at(1, 9, 0), Balance: ptr(2000)},
		},
		{
			name: "buy goods till",
			body: "TKD4E5F6G7 Confirmed. Ksh350.00 paid to MWANGI GROCERS. on 14/7/26 at 6:40 PM.New M-PESA balance is Ksh1,193.50. Transaction cost, Ksh0.00. Amount you can transact within the day is 497,950.00.",
			want: Message{Code: "TKD4E5F6G7", Kind: KindTill, Amount: 350, Counterparty: "MWANGI GROCERS", OccurredAt: at(14, 18, 40), Balance: ptr(1193.50)},
		},
		{
			name: "pochi la biashara",
			body: "TKP1Q2R3S4 Confirmed. Ksh200.00 sent to MAMA NJERI SHOP on 14/7/26 at 7:15 PM. New M-PESA balance is Ksh993.50. Transaction cost, Ksh0.00.",
			want: Message{Code: "TKP1Q2R3S4", Kind: KindPochi, Amount: 200, Counterparty: "MAMA NJERI SHOP", OccurredAt: at(14, 19, 15), Balance: ptr(993.50)},
		},
		{
			name: "withdrawal at agent",
			body: "TKE5F6G7H8 Confirmed.on 14/7/26 at 7:10 PMWithdraw Ksh2,000.00 from 123456 - JOYLAND AGENCIES Westlands New M-PESA balance is Ksh1,163.50. Transaction cost, Ksh29.00. Amount you can transact within the day is 495,950.00.",
			want: Message{Code: "TKE5F6G7H8", Kind: KindWithdrawal, Amount: 2000, Fee: 29, Counterparty: "JOYLAND AGENCIES Westlands", CounterpartyPhone: "123456", OccurredAt: at(14, 19, 10), Balance: ptr(1163.50)},
		},
		{
			name: "deposit at agent",
			body: "TKF6G7H8I9 Confirmed. On 15/7/26 at 9:00 AM Give Ksh3,000.00 cash to JOYLAND AGENCIES Westlands New M-PESA balance is Ksh4,163.50. You can now access M-PESA via *334#",
			want: Message{Code: "TKF6G7H8I9", Kind: KindDeposit, Amount: 3000, Counterparty: "JOYLAND AGENCIES Westlands", OccurredAt: at(15, 9, 0), Balance: ptr(4163.50)},
		},
		{
			name: "airtime for self",
			body: "TKG7H8I9J0 confirmed.You bought Ksh100.00 of airtime on 15/7/26 at 9:30 AM.New M-PESA balance is Ksh4,063.50. Transaction cost, Ksh0.00. Amount you can transact within the day is 499,900.00.",
			want: Message{Code: "TKG7H8I9J0", Kind: KindAirtime, Amount: 100, Counterparty: "Safaricom Airtime", OccurredAt: at(15, 9, 30), Balance: ptr(4063.50)},
		},
		{
			name: "airtime for other number",
			body: "TKG8H9I0J1 Confirmed.You bought Ksh50.00 of airtime for 254722333444 on 15/7/26 at 9:45 AM.New M-PESA balance is Ksh4,013.50. Transaction cost, Ksh0.00.",
			want: Message{Code: "TKG8H9I0J1", Kind: KindAirtime, Amount: 50, Counterparty: "Safaricom Airtime", CounterpartyPhone: "254722333444", OccurredAt: at(15, 9, 45), Balance: ptr(4013.50)},
		},
		{
			name: "fuliza draw (no date in message)",
			body: "TKH1I2J3K4 Confirmed. Fuliza M-Pesa amount is Ksh 513.00. Access Fee charged Ksh 5.13. Total Fuliza M-Pesa outstanding amount is Ksh 518.13 due on 13/08/26. To check daily charges, Dial *234*0#OK Select Query Charges",
			want: Message{Code: "TKH1I2J3K4", Kind: KindFulizaDraw, Amount: 513, Fee: 5.13, Counterparty: "Fuliza M-PESA", OccurredAt: receivedAt, OtherBalance: ptr(518.13)},
		},
		{
			name: "fuliza repayment",
			body: "TKH2I3J4K5 Confirmed. Ksh 518.13 from your M-PESA has been used to fully pay your outstanding Fuliza M-PESA. Available Fuliza M-PESA limit is Ksh 2,000.00. M-PESA balance is Ksh1,481.87.",
			want: Message{Code: "TKH2I3J4K5", Kind: KindFulizaRepayment, Amount: 518.13, Counterparty: "Fuliza M-PESA", OccurredAt: receivedAt, Balance: ptr(1481.87), OtherBalance: ptr(0)},
		},
		{
			name: "fuliza partial repayment",
			body: "TKH3I4J5K6 Confirmed. Ksh 200.00 from your M-PESA has been used to partially pay your outstanding Fuliza M-PESA. Available Fuliza M-PESA limit is Ksh 1,700.00. M-PESA balance is Ksh0.00.",
			want: Message{Code: "TKH3I4J5K6", Kind: KindFulizaRepayment, Amount: 200, Counterparty: "Fuliza M-PESA", OccurredAt: receivedAt, Balance: ptr(0)},
		},
		{
			name: "to m-shwari",
			body: "TKH8I9J0K1 Confirmed. Ksh1,000.00 transferred to M-Shwari account on 15/7/26 at 10:00 AM. M-PESA balance is Ksh3,063.50 .New M-Shwari saving account balance is Ksh11,000.00. Transaction cost Ksh.0.00",
			want: Message{Code: "TKH8I9J0K1", Kind: KindToMshwari, Amount: 1000, Counterparty: "M-Shwari", OccurredAt: at(15, 10, 0), Balance: ptr(3063.50), OtherBalance: ptr(11000)},
		},
		{
			name: "from m-shwari",
			body: "TKI9J0K1L2 Confirmed. Ksh500.00 transferred from M-Shwari account on 15/7/26 at 11:00 AM. M-Shwari balance is Ksh10,500.00 .M-PESA balance is Ksh3,563.50 .Transaction cost Ksh.0.00",
			want: Message{Code: "TKI9J0K1L2", Kind: KindFromMshwari, Amount: 500, Counterparty: "M-Shwari", OccurredAt: at(15, 11, 0), Balance: ptr(3563.50), OtherBalance: ptr(10500)},
		},
		{
			name: "reversal",
			body: "TKJ0K1L2M3 Confirmed. Transaction TKB2C3D4E5 has been reversed. Your M-PESA balance is Ksh3,257.50.",
			want: Message{Code: "TKJ0K1L2M3", Kind: KindReversal, ReversedCode: "TKB2C3D4E5", OccurredAt: receivedAt, Balance: ptr(3257.50)},
		},
		{
			name: "loan disbursement looks like received",
			body: "TKL1M2N3O4 Confirmed.You have received Ksh3,000.00 from TALA 303030 on 18/7/26 at 8:12 AM New M-PESA balance is Ksh3,100.00.",
			want: Message{Code: "TKL1M2N3O4", Kind: KindReceived, Amount: 3000, Counterparty: "TALA", CounterpartyPhone: "303030", OccurredAt: at(18, 8, 12), Balance: ptr(3100)},
		},
		{
			name: "four digit year and multiline body",
			body: "TKM1N2O3P4 Confirmed.\nYou have received Ksh10.00 from\nPETER OTIENO 0733000111 on 2/7/2026 at 12:01 AM\nNew M-PESA balance is Ksh10.00.",
			want: Message{Code: "TKM1N2O3P4", Kind: KindReceived, Amount: 10, Counterparty: "PETER OTIENO", CounterpartyPhone: "0733000111", OccurredAt: at(2, 0, 1), Balance: ptr(10)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.body, receivedAt)
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			assertMessage(t, *got, tc.want)
		})
	}
}

// Wordings and encodings that used to land in "not recognised".
func TestParseTolerant(t *testing.T) {
	cases := []struct {
		name, body string
		want       Message
	}{
		{"narrow no-break space in time", "TKA1B2C3D4 Confirmed.You have received Ksh500.00 from JOHN KAMAU 0712345678 on 14/7/26 at 10:32\u202fAM New M-PESA balance is Ksh3,250.50.",
			Message{Code: "TKA1B2C3D4", Kind: KindReceived, Amount: 500, Counterparty: "JOHN KAMAU", CounterpartyPhone: "0712345678", OccurredAt: at(14, 10, 32), Balance: ptr(3250.50)}},
		{"no-break space and zero-width mark", "\u200eTKA1B2C3D4 Confirmed.You have received\u00a0Ksh500.00 from JOHN KAMAU on 14/7/26 at 10:32 AM New M-PESA balance is Ksh3,250.50.",
			Message{Code: "TKA1B2C3D4", Kind: KindReceived, Amount: 500, Counterparty: "JOHN KAMAU", OccurredAt: at(14, 10, 32), Balance: ptr(3250.50)}},
		{"received without a date", "TKA1B2C3D4 Confirmed. You have received Ksh500.00 from ZIIDI MMF. New M-PESA balance is Ksh3,250.50.",
			Message{Code: "TKA1B2C3D4", Kind: KindReceived, Amount: 500, Counterparty: "ZIIDI MMF", OccurredAt: receivedAt, Balance: ptr(3250.50)}},
		{"greeting before the code", "Congratulations! TKA1B2C3D4 confirmed. You bought Ksh20.00 of airtime on 14/7/26 at 10:32 AM. New M-PESA balance is Ksh3.00.",
			Message{Code: "TKA1B2C3D4", Kind: KindAirtime, Amount: 20, Counterparty: "Safaricom Airtime", OccurredAt: at(14, 10, 32), Balance: ptr(3)}},
		{"reversal, longer wording", "TKA1B2C3D4 confirmed. Reversal of transaction TKB2C3D4E5 has been successfully reversed on 14/7/26 at 1:00 PM and Ksh500.00 is credited to your M-PESA account. New M-PESA account balance is Ksh3,257.50.",
			Message{Code: "TKA1B2C3D4", Kind: KindReversal, ReversedCode: "TKB2C3D4E5", OccurredAt: at(14, 13, 0), Balance: ptr(3257.50)}},
		{"transfer from another product", "TKA1B2C3D4 Confirmed. Ksh500.00 transferred from KCB M-PESA account on 14/7/26 at 1:00 PM. New M-PESA balance is Ksh3,257.50.",
			Message{Code: "TKA1B2C3D4", Kind: KindReceived, Amount: 500, Counterparty: "KCB M-PESA", OccurredAt: at(14, 13, 0), Balance: ptr(3257.50)}},
		{"new outgoing wording", "TKA1B2C3D4 Confirmed. You have invested Ksh1,000.00 in ZIIDI MMF on 14/7/26 at 1:00 PM. New M-PESA balance is Ksh257.50. Transaction cost, Ksh0.00.",
			Message{Code: "TKA1B2C3D4", Kind: KindSent, Amount: 1000, Counterparty: "ZIIDI MMF", OccurredAt: at(14, 13, 0), Balance: ptr(257.50)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.body, receivedAt)
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			assertMessage(t, *got, tc.want)
		})
	}
}

func assertMessage(t *testing.T, got, want Message) {
	t.Helper()
	if got.Code != want.Code || got.Kind != want.Kind || got.Amount != want.Amount || got.Fee != want.Fee ||
		got.Counterparty != want.Counterparty || got.CounterpartyPhone != want.CounterpartyPhone ||
		got.AccountRef != want.AccountRef || got.ReversedCode != want.ReversedCode {
		t.Errorf("fields mismatch\n got: %+v\nwant: %+v", got, want)
	}
	if !got.OccurredAt.Equal(want.OccurredAt) {
		t.Errorf("OccurredAt = %v, want %v", got.OccurredAt, want.OccurredAt)
	}
	if !floatPtrEq(got.Balance, want.Balance) {
		t.Errorf("Balance = %v, want %v", deref(got.Balance), deref(want.Balance))
	}
	if !floatPtrEq(got.OtherBalance, want.OtherBalance) {
		t.Errorf("OtherBalance = %v, want %v", deref(got.OtherBalance), deref(want.OtherBalance))
	}
}

func floatPtrEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestParseRejects(t *testing.T) {
	cases := []struct {
		name string
		body string
		want error
	}{
		{"failed transaction", "Failed. You do not have enough money in your M-PESA account to send Ksh5,000.00. Your M-PESA balance is Ksh120.00.", ErrNotTransaction},
		{"promotion", "Get 50% off your next bundle purchase. Dial *544#", ErrNotTransaction},
		{"balance query without code", "Your account balance was: M-PESA Account : Ksh120.00 on 14/7/26 at 9:00 AM.", ErrNotTransaction},
		{"unknown confirmed format", "TKZ9Y8X7W6 Confirmed. Your Bonga points have been redeemed for a 1GB bundle.", ErrUnrecognized},
		{"loan notice is not guessed at", "TKZ9Y8X7W6 Confirmed. Your loan of Ksh500.00 has been credited. New M-PESA balance is Ksh700.00.", ErrUnrecognized},
		{"new wording without a balance", "TKZ9Y8X7W6 Confirmed. Ksh500.00 has been credited.", ErrUnrecognized},
		{"code-like word in a promotion", "Win big! Dial *334# and get PROMOTIONS today", ErrNotTransaction},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.body, receivedAt); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMatchLender(t *testing.T) {
	cases := map[string]string{
		"TALA":                     "tala",
		"Branch Microfinance Bank": "branch",
		"KCB M-PESA":               "kcb_mpesa",
		"HUSTLER FUND":             "hustler_fund",
		"TALANTA HOTEL":            "",
		"JOHN KAMAU":               "",
		"Fuliza M-PESA":            "fuliza",
	}
	for name, want := range cases {
		l, ok := MatchLender(name)
		got := ""
		if ok {
			got = l.Key
		}
		if got != want {
			t.Errorf("MatchLender(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestIdempotencyKey(t *testing.T) {
	if got := IdempotencyKey(" tkb2c3d4e5 "); got != "mpesa:TKB2C3D4E5" {
		t.Fatal(got)
	}
	if got := FulizaKey("TKB2C3D4E5"); got != "mpesa:TKB2C3D4E5:fuliza" {
		t.Fatal(got)
	}
}
