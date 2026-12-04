package service

import (
	"testing"
	"time"

	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
)

const mpesaAcct = 7

func parse(t *testing.T, body string) *mpesa.Message {
	t.Helper()
	m, err := mpesa.Parse(body, time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return m
}

func f(v float64) *float64 { return &v }

func TestPlanMpesaDefaults(t *testing.T) {
	cases := []struct {
		name               string
		body               string
		typ, title, cat    string
		amount, fee        float64
		inflow             bool
		counterKey, lender string
		key                string
	}{
		{name: "received -> income", body: "TKA1B2C3D4 Confirmed.You have received Ksh1,500.00 from JOHN KAMAU 0712345678 on 14/7/26 at 10:32 AM New M-PESA balance is Ksh3,250.50.",
			typ: "income", title: "From JOHN KAMAU", cat: catReceived, amount: 1500, key: "mpesa:TKA1B2C3D4"},
		{name: "deposit -> income", body: "TKF6G7H8I9 Confirmed. On 15/7/26 at 9:00 AM Give Ksh3,000.00 cash to JOYLAND AGENCIES Westlands New M-PESA balance is Ksh4,163.50.",
			typ: "income", title: "Cash deposit", cat: catDeposit, amount: 3000, key: "mpesa:TKF6G7H8I9"},
		{name: "sent -> expense with fee", body: "TKB2C3D4E5 Confirmed. Ksh500.00 sent to JANE WANJIKU 0722111222 on 14/7/26 at 1:05 PM. New M-PESA balance is Ksh2,750.50. Transaction cost, Ksh7.00.",
			typ: "expense", title: "To JANE WANJIKU", cat: catSendMoney, amount: 500, fee: 7, key: "mpesa:TKB2C3D4E5"},
		{name: "paybill -> bills", body: "TKC3D4E5F6 Confirmed. Ksh1,200.00 sent to KPLC PREPAID for account 37123456789 on 14/7/26 at 2:15 PM New M-PESA balance is Ksh1,543.50. Transaction cost, Ksh5.00.",
			typ: "expense", title: "KPLC PREPAID (37123456789)", cat: catBills, amount: 1200, fee: 5, key: "mpesa:TKC3D4E5F6"},
		{name: "till -> shopping", body: "TKD4E5F6G7 Confirmed. Ksh350.00 paid to MWANGI GROCERS. on 14/7/26 at 6:40 PM.New M-PESA balance is Ksh1,193.50. Transaction cost, Ksh0.00.",
			typ: "expense", title: "MWANGI GROCERS", cat: catShopping, amount: 350, key: "mpesa:TKD4E5F6G7"},
		{name: "withdrawal -> expense with fee", body: "TKE5F6G7H8 Confirmed.on 14/7/26 at 7:10 PMWithdraw Ksh2,000.00 from 123456 - JOYLAND AGENCIES Westlands New M-PESA balance is Ksh1,163.50. Transaction cost, Ksh29.00.",
			typ: "expense", title: "Cash withdrawal", cat: catWithdrawal, amount: 2000, fee: 29, key: "mpesa:TKE5F6G7H8"},
		{name: "airtime -> expense", body: "TKG7H8I9J0 confirmed.You bought Ksh100.00 of airtime on 15/7/26 at 9:30 AM.New M-PESA balance is Ksh4,063.50. Transaction cost, Ksh0.00.",
			typ: "expense", title: "Airtime", cat: catAirtime, amount: 100, key: "mpesa:TKG7H8I9J0"},
		{name: "to m-shwari -> transfer out", body: "TKH8I9J0K1 Confirmed. Ksh1,000.00 transferred to M-Shwari account on 15/7/26 at 10:00 AM. M-PESA balance is Ksh3,063.50 .New M-Shwari saving account balance is Ksh11,000.00. Transaction cost Ksh.0.00",
			typ: "transfer", title: "Invest in M-Shwari", amount: 1000, counterKey: "invest:mshwari:7", key: "mpesa:TKH8I9J0K1"},
		{name: "from m-shwari -> transfer in", body: "TKI9J0K1L2 Confirmed. Ksh500.00 transferred from M-Shwari account on 15/7/26 at 11:00 AM. M-Shwari balance is Ksh10,500.00 .M-PESA balance is Ksh3,563.50 .Transaction cost Ksh.0.00",
			typ: "transfer", title: "Withdraw from M-Shwari", amount: 500, inflow: true, counterKey: "invest:mshwari:7", key: "mpesa:TKI9J0K1L2"},
		{name: "fuliza draw -> loan transfer in with access fee", body: "TKH1I2J3K4 Confirmed. Fuliza M-Pesa amount is Ksh 513.00. Access Fee charged Ksh 5.13. Total Fuliza M-Pesa outstanding amount is Ksh 518.13 due on 13/08/26.",
			typ: "transfer", title: "Fuliza overdraft", amount: 513, fee: 5.13, inflow: true, counterKey: "loan:fuliza:7", lender: "fuliza", key: "mpesa:TKH1I2J3K4:fuliza"},
		{name: "fuliza repayment -> loan transfer out", body: "TKH2I3J4K5 Confirmed. Ksh 518.13 from your M-PESA has been used to fully pay your outstanding Fuliza M-PESA. Available Fuliza M-PESA limit is Ksh 2,000.00. M-PESA balance is Ksh1,481.87.",
			typ: "transfer", title: "Fuliza repayment", amount: 518.13, counterKey: "loan:fuliza:7", lender: "fuliza", key: "mpesa:TKH2I3J4K5"},
		{name: "lender disbursement -> borrowing, not income", body: "TKL1M2N3O4 Confirmed.You have received Ksh3,000.00 from TALA 303030 on 18/7/26 at 8:12 AM New M-PESA balance is Ksh3,100.00.",
			typ: "transfer", title: "Loan from Tala", amount: 3000, inflow: true, counterKey: "loan:tala", lender: "tala", key: "mpesa:TKL1M2N3O4"},
		{name: "paybill to lender -> repayment", body: "TKL2M3N4O5 Confirmed. Ksh3,300.00 sent to TALA for account 0712345678 on 1/8/26 at 9:00 AM New M-PESA balance is Ksh200.00. Transaction cost, Ksh23.00.",
			typ: "transfer", title: "Repay Tala", amount: 3300, fee: 23, counterKey: "loan:tala", lender: "tala", key: "mpesa:TKL2M3N4O5"},
		{name: "paybill to a money market fund -> invested, not spent", body: "TKM1N2O3P4 Confirmed. Ksh5,000.00 sent to CIC MONEY MARKET FUND for account 123456 on 2/8/26 at 9:00 AM New M-PESA balance is Ksh1,200.00. Transaction cost, Ksh13.00.",
			typ: "transfer", title: "Invest in CIC Money Market", amount: 5000, fee: 13, counterKey: "invest:cic:7", key: "mpesa:TKM1N2O3P4"},
		{name: "watu phone loan stays an expense", body: "TKM2N3O4P5 Confirmed. Ksh1,000.00 sent to WATU CREDIT PAYBILL for account 41725208 on 2/8/26 at 9:00 AM New M-PESA balance is Ksh200.00. Transaction cost, Ksh10.00.",
			typ: "expense", title: "WATU CREDIT PAYBILL (41725208)", cat: catBills, amount: 1000, fee: 10, key: "mpesa:TKM2N3O4P5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := planMpesa(parse(t, tc.body), mpesaAcct, nil, false, nil)
			if p.Action != "post" {
				t.Fatalf("action = %q (%s)", p.Action, p.Reason)
			}
			got := p.Posting
			if got.Type != tc.typ || got.Title != tc.title || got.Category != tc.cat || got.Amount != tc.amount || got.Fee != tc.fee || p.Key != tc.key {
				t.Fatalf("posting = %+v key=%s", got, p.Key)
			}
			if tc.typ == "transfer" {
				if p.Counter == nil || p.Counter.SystemKey != tc.counterKey || p.Counter.Lender != tc.lender || p.Inflow != tc.inflow {
					t.Fatalf("counter = %+v inflow=%v", p.Counter, p.Inflow)
				}
			} else if got.AccountID != mpesaAcct {
				t.Fatalf("account = %d", got.AccountID)
			}
		})
	}
}

func TestPlanFulizaOpeningBalance(t *testing.T) {
	// Outstanding after the draw is 518.13, i.e. 513 + 5.13 borrowed now, so
	// nothing was owed before: the created Fuliza account opens at 0.
	m := parse(t, "TKH1I2J3K4 Confirmed. Fuliza M-Pesa amount is Ksh 513.00. Access Fee charged Ksh 5.13. Total Fuliza M-Pesa outstanding amount is Ksh 518.13 due on 13/08/26.")
	p := planMpesa(m, mpesaAcct, nil, false, nil)
	if p.Counter.Opening != 0 || *p.Counter.Reported != -518.13 {
		t.Fatalf("opening=%v reported=%v", p.Counter.Opening, *p.Counter.Reported)
	}
	// With 200 already owed, the account opens at -200.
	m.OtherBalance = f(718.13)
	p = planMpesa(m, mpesaAcct, nil, false, nil)
	if p.Counter.Opening != -200 {
		t.Fatalf("opening=%v", p.Counter.Opening)
	}
}

func TestPlanReversal(t *testing.T) {
	m := parse(t, "TKJ0K1L2M3 Confirmed. Transaction TKB2C3D4E5 has been reversed. Your M-PESA balance is Ksh3,257.50.")
	p := planMpesa(m, mpesaAcct, nil, false, nil)
	if p.Action != "reverse" || p.Key != "mpesa:TKB2C3D4E5" {
		t.Fatalf("plan = %+v", p)
	}
}

const rentSMS = "TKC4D5E6F7 Confirmed. Ksh15,000.00 sent to SUNRISE APARTMENTS LTD for account HOUSE B4 on 1/7/26 at 9:00 AM New M-PESA balance is Ksh2,000.00. Transaction cost, Ksh108.00."

func TestRuleKeys(t *testing.T) {
	keys := ruleKeys(parse(t, rentSMS))
	if len(keys) != 2 || keys[0] != [2]string{"paybill_account", "SUNRISE APARTMENTS LTD|HOUSE B4"} || keys[1] != [2]string{"counterparty", "SUNRISE APARTMENTS LTD"} {
		t.Fatalf("keys = %v", keys)
	}
}

func TestPlanRules(t *testing.T) {
	m := parse(t, rentSMS)

	p := planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "categorize", Category: "Rent", Title: "Rent"}, false, nil)
	if p.Action != "post" || p.Posting.Category != "Rent" || p.Posting.Title != "Rent" || p.Posting.Fee != 108 {
		t.Fatalf("categorize: %+v", p)
	}

	// A categorize rule means "I've seen this before": post even in review-all mode.
	p = planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "categorize", Category: "Rent"}, true, nil)
	if p.Action != "post" {
		t.Fatalf("categorize+reviewAll should post, got %q", p.Action)
	}

	p = planMpesa(m, mpesaAcct, nil, true, nil)
	if p.Action != "review" {
		t.Fatalf("reviewAll without rule should review, got %q", p.Action)
	}

	p = planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "ignore"}, false, nil)
	if p.Action != "ignore" {
		t.Fatalf("ignore: %q", p.Action)
	}

	p = planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "review"}, false, nil)
	if p.Action != "review" {
		t.Fatalf("review: %q", p.Action)
	}

	bank := 42
	p = planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "transfer", TargetAccountID: &bank, Title: "Top up savings"}, false, nil)
	if p.Posting.Type != "transfer" || p.Counter.ID != bank || p.Inflow || p.Posting.Fee != 108 || p.Posting.Title != "Top up savings" {
		t.Fatalf("transfer: %+v counter=%+v", p.Posting, p.Counter)
	}
}

func TestPlanOverride(t *testing.T) {
	m := parse(t, rentSMS)
	p := planMpesa(m, mpesaAcct, &models.MpesaRule{Action: "ignore"}, true, &planOverride{Category: "Housing", Title: "July rent"})
	if p.Action != "post" || p.Posting.Category != "Housing" || p.Posting.Title != "July rent" {
		t.Fatalf("override should win over rules and review mode: %+v", p)
	}

	received := parse(t, "TKA1B2C3D4 Confirmed.You have received Ksh1,500.00 from JOHN KAMAU 0712345678 on 14/7/26 at 10:32 AM New M-PESA balance is Ksh3,250.50.")
	p = planMpesa(received, mpesaAcct, nil, false, &planOverride{TransferAccountID: 9})
	if p.Posting.Type != "transfer" || !p.Inflow || p.Counter.ID != 9 || p.Posting.Fee != 0 {
		t.Fatalf("transfer override: %+v", p)
	}
}

func TestMpesaEffect(t *testing.T) {
	cases := map[string]float64{
		"TKB2C3D4E5 Confirmed. Ksh500.00 sent to JANE WANJIKU 0722111222 on 14/7/26 at 1:05 PM. New M-PESA balance is Ksh2,750.50. Transaction cost, Ksh7.00.":         -507,
		"TKI9J0K1L2 Confirmed. Ksh500.00 transferred from M-Shwari account on 15/7/26 at 11:00 AM. M-Shwari balance is Ksh10,500.00 .M-PESA balance is Ksh3,563.50 .":  500,
		"TKH1I2J3K4 Confirmed. Fuliza M-Pesa amount is Ksh 513.00. Access Fee charged Ksh 5.13. Total Fuliza M-Pesa outstanding amount is Ksh 518.13 due on 13/08/26.": 513,
		"TKJ0K1L2M3 Confirmed. Transaction TKB2C3D4E5 has been reversed. Your M-PESA balance is Ksh3,257.50.":                                                          0,
	}
	for body, want := range cases {
		if got := mpesaEffect(parse(t, body)); got != want {
			t.Errorf("effect(%s…) = %v, want %v", body[:10], got, want)
		}
	}
}

func TestIsMpesaSender(t *testing.T) {
	for s, want := range map[string]bool{"MPESA": true, "M-PESA": true, "mpesa": true, " MPESA ": true, "SAFARICOM": false, "0722000000": false, "MPESAX": false} {
		if IsMpesaSender(s) != want {
			t.Errorf("IsMpesaSender(%q) != %v", s, want)
		}
	}
}

func TestPlanStatementZiidiRows(t *testing.T) {
	cases := []struct {
		kind   mpesa.Kind
		party  string
		inflow bool
		title  string
	}{
		{mpesa.KindSent, "ZIIDI MMF", false, "Invest in Ziidi MMF"},
		{mpesa.KindReceived, "ZIIDI MMF", true, "Withdraw from Ziidi MMF"},
		{mpesa.KindReceived, "XYZ Money Market Fund", true, "Withdraw from XYZ Money Market Fund"},
	}
	for _, c := range cases {
		m := &mpesa.Message{Code: "UK6JR166KI", Kind: c.kind, Amount: 20000, Counterparty: c.party}
		p := planMpesa(m, 7, nil, true, nil)
		if p.Action != "post" || p.Posting.Type != "transfer" || p.Posting.Title != c.title || p.Inflow != c.inflow ||
			p.Counter == nil || p.Counter.Type != "investment" || p.Counter.ParentAccountID != 7 {
			t.Fatalf("%s %q: plan = %+v counter=%+v", c.kind, c.party, p, p.Counter)
		}
	}
	// A shop whose name contains an investment word is still a purchase.
	m := &mpesa.Message{Code: "UK6JR166KJ", Kind: mpesa.KindTill, Amount: 50, Counterparty: "MMF HARDWARE"}
	if p := planMpesa(m, 7, nil, false, nil); p.Posting.Type != "expense" {
		t.Fatalf("till plan = %+v", p.Posting)
	}
}
