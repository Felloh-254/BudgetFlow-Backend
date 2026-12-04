package mpesa

import (
	"regexp"
	"strings"
)

// Investment is a savings or investment product funded from M-Pesa (Ziidi,
// M-Shwari, a money market fund...). Money sent to it is invested, not
// spent, and money coming back is principal first and interest after.
type Investment struct {
	Key   string // stable id used in the tracked account's system key
	Name  string // display name
	Match []string
}

// KnownInvestments lists common products reached from M-Pesa. Products not
// listed are still recognised by the generic keywords below.
var KnownInvestments = []Investment{
	{Key: "ziidi", Name: "Ziidi MMF", Match: []string{"ZIIDI"}},
	{Key: "mshwari", Name: "M-Shwari", Match: []string{"M-SHWARI", "MSHWARI"}},
	{Key: "mali", Name: "Mali", Match: []string{"MALI UNIT TRUST", "M-PESA MALI", "MPESA MALI"}},
	{Key: "makiba", Name: "M-Akiba", Match: []string{"M-AKIBA", "MAKIBA"}},
	{Key: "cic", Name: "CIC Money Market", Match: []string{"CIC MMF", "CIC MONEY MARKET", "CIC ASSET MANAGEMENT", "CIC UNIT TRUST"}},
	{Key: "etica", Name: "Etica MMF", Match: []string{"ETICA"}},
	{Key: "cytonn", Name: "Cytonn MMF", Match: []string{"CYTONN"}},
	{Key: "ndovu", Name: "Ndovu", Match: []string{"NDOVU"}},
	{Key: "sanlam", Name: "Sanlam MMF", Match: []string{"SANLAM MMF", "SANLAM MONEY MARKET", "SANLAM UNIT TRUST", "SANLAM INVESTMENTS"}},
	{Key: "britam", Name: "Britam MMF", Match: []string{"BRITAM MMF", "BRITAM MONEY MARKET", "BRITAM UNIT TRUST", "BRITAM ASSET"}},
	{Key: "lofty", Name: "Lofty-Corban MMF", Match: []string{"LOFTY CORBAN", "LOFTY-CORBAN"}},
	{Key: "nabo", Name: "Nabo Africa MMF", Match: []string{"NABO"}},
	{Key: "kuza", Name: "Kuza MMF", Match: []string{"KUZA MMF", "KUZA MONEY MARKET"}},
}

// Words that mark an unlisted product as an investment.
var genericInvestmentRE = regexp.MustCompile(`(?i)\b(?:mmf|money\s+market|unit\s+trust|unittrust)\b`)

var investmentKeyRE = regexp.MustCompile(`[^a-z0-9]+`)

// MatchInvestment returns the investment product a counterparty belongs to.
// Known products match on whole words; otherwise a name carrying "MMF",
// "Money Market" or "Unit Trust" is its own product, keyed by its name.
func MatchInvestment(counterparty string) (Investment, bool) {
	name := " " + strings.ToUpper(normalizeWords(counterparty)) + " "
	for _, inv := range KnownInvestments {
		for _, m := range inv.Match {
			if strings.Contains(name, " "+m+" ") {
				return inv, true
			}
		}
	}
	if genericInvestmentRE.MatchString(counterparty) {
		display := strings.TrimSpace(counterparty)
		key := strings.Trim(investmentKeyRE.ReplaceAllString(strings.ToLower(display), "-"), "-")
		if key == "" {
			return Investment{}, false
		}
		if len(key) > 40 {
			key = key[:40]
		}
		return Investment{Key: key, Name: display}, true
	}
	return Investment{}, false
}
