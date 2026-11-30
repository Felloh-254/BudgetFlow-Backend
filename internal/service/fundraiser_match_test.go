package service

import (
	"strings"
	"testing"

	"budgetapp/internal/models"
)

func TestNormalizePhone(t *testing.T) {
	cases := map[string]string{
		"0712 345 678":  "254712345678",
		"+254712345678": "254712345678",
		"254712345678":  "254712345678",
		"712345678":     "254712345678",
		"0110123456":    "254110123456",
		"0712***678":    "254712***678",
		"2547******678": "2547******678",
		"":              "",
		"522522":        "522522",
	}
	for in, want := range cases {
		if got := NormalizePhone(in); got != want {
			t.Errorf("NormalizePhone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPhonesMatch(t *testing.T) {
	cases := []struct {
		pledge, payer string
		want          bool
	}{
		{"0712345678", "254712345678", true},
		{"0712345678", "0712***678", true},
		{"0712345678", "0712***679", false},
		{"0712345678", "0722***678", false},
		{"0712345678", "07***78", false}, // too little visible to be sure
		{"0712345678", "", false},
		{"", "0712345678", false},
		{"0712345678", "0712345679", false},
	}
	for _, c := range cases {
		if got := PhonesMatch(c.pledge, c.payer); got != c.want {
			t.Errorf("PhonesMatch(%q, %q) = %v, want %v", c.pledge, c.payer, got, c.want)
		}
	}
}

func TestMaskPhone(t *testing.T) {
	if got := MaskPhone("0712345678"); got != "254712***678" {
		t.Fatal(got)
	}
	if got := MaskPhone("0712***678"); got != "254712***678" {
		t.Fatal(got)
	}
}

func TestMatchPledge(t *testing.T) {
	pledges := []models.Pledge{
		{ID: 1, Name: "Jane", Phone: "254712345678", Amount: 1000, Ref: "HRB7K-1", Paid: 1000},
		{ID: 2, Name: "Jane again", Phone: "254712345678", Amount: 500, Ref: "HRB7K-2"},
		{ID: 3, Name: "Peter", Phone: "254733000111", Amount: 2000, Ref: "HRB7K-3"},
	}
	if p, how := matchPledge(pledges, "hrb7k-3", "0712345678"); p == nil || p.ID != 3 || how != "ref" {
		t.Fatalf("ref should win: %v %s", p, how)
	}
	if p, how := matchPledge(pledges, "", "0712***678"); p == nil || p.ID != 2 || how != "phone" {
		t.Fatalf("phone match should prefer the pledge with a balance: %v %s", p, how)
	}
	if p, _ := matchPledge(pledges, "HRB7K", "0799000000"); p != nil {
		t.Fatalf("no match expected, got %v", p)
	}
}

func TestComputeStats(t *testing.T) {
	f := &models.Fundraiser{TargetAmount: 10000}
	one := 1
	pledges := []models.Pledge{
		{ID: 1, Amount: 1000, Paid: 1500}, // overpaid counts as paid, capped
		{ID: 2, Amount: 2000, Paid: 500},
		{ID: 3, Amount: 3000},
	}
	contribs := []models.Contribution{
		{Amount: 1500, Phone: "0712345678", PledgeID: &one},
		{Amount: 500, Phone: "254712345678", PledgeID: &one},
		{Amount: 300, ContributorName: "Cash at church"},
	}
	expenses := []models.FundExpense{{Amount: 400, Fee: 10}}
	s := computeStats(f, 1890, pledges, contribs, expenses)
	if s.Raised != 2300 || s.Spent != 410 || s.Pledged != 6000 || s.PledgedPaid != 1500 || s.Outstanding != 4500 {
		t.Fatalf("totals: %+v", s)
	}
	if s.Contributors != 2 || s.Unmatched != 1 || s.PledgesFull != 1 || s.PledgesPartial != 1 || s.PledgesUnpaid != 1 {
		t.Fatalf("counts: %+v", s)
	}
	if s.PercentOfTarget != 23 {
		t.Fatalf("percent: %v", s.PercentOfTarget)
	}
}

func TestRandomCode(t *testing.T) {
	c := randomCode(5, codeAlphabet)
	if len(c) != 5 || strings.ContainsAny(c, "01OIL") {
		t.Fatal(c)
	}
}
