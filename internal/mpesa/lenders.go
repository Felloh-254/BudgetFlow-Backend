package mpesa

import "strings"

// Lender is a known digital lender whose disbursements arrive as M-Pesa
// "received" messages and whose repayments are Paybill payments. Recognising
// them stops a loan from being counted as income.
type Lender struct {
	Key   string // stable id stored on loan accounts, e.g. "tala"
	Name  string // display name
	Match []string
}

// KnownLenders lists common Kenyan mobile lenders. Users can add their own
// through categorisation rules; this list only provides sensible defaults.
var KnownLenders = []Lender{
	{Key: "fuliza", Name: "Fuliza", Match: []string{"FULIZA"}},
	{Key: "mshwari_loan", Name: "M-Shwari Loan", Match: []string{"M-SHWARI LOAN", "MSHWARI LOAN"}},
	{Key: "kcb_mpesa", Name: "KCB M-Pesa", Match: []string{"KCB M-PESA", "KCB MPESA"}},
	{Key: "hustler_fund", Name: "Hustler Fund", Match: []string{"HUSTLER FUND", "FINANCIAL INCLUSION FUND"}},
	{Key: "tala", Name: "Tala", Match: []string{"TALA"}},
	{Key: "branch", Name: "Branch", Match: []string{"BRANCH MICROFINANCE", "BRANCH INTERNATIONAL", "BRANCH"}},
	{Key: "zenka", Name: "Zenka", Match: []string{"ZENKA"}},
	{Key: "okash", Name: "OKash", Match: []string{"OKASH", "BLUE RIDGE"}},
	{Key: "timiza", Name: "Timiza", Match: []string{"TIMIZA"}},
	{Key: "eazzy_loan", Name: "Equity Eazzy Loan", Match: []string{"EAZZY LOAN"}},
}

// LenderByKey returns the lender with the given key.
func LenderByKey(key string) (Lender, bool) {
	for _, l := range KnownLenders {
		if l.Key == key {
			return l, true
		}
	}
	return Lender{}, false
}

// MatchLender returns the known lender a counterparty name belongs to.
// Matching is on whole words so "TALANTA HOTEL" is not mistaken for Tala.
func MatchLender(counterparty string) (Lender, bool) {
	name := " " + strings.ToUpper(normalizeWords(counterparty)) + " "
	for _, l := range KnownLenders {
		for _, m := range l.Match {
			if strings.Contains(name, " "+m+" ") {
				return l, true
			}
		}
	}
	return Lender{}, false
}

func normalizeWords(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '.' || r == ',' || r == '(' || r == ')'
	}), " ")
}
